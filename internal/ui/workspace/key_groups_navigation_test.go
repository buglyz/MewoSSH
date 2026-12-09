package workspace

import (
	"context"
	"fmt"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/core"

	"github.com/egoist/mygo/ui"
)

func TestWorkbenchKeyGroupNavigation(t *testing.T) {
	ctx := context.Background()
	c, err := NewController(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	dispatch := make(chan func(), 16)
	c.postUITest = func(fn func()) { dispatch <- fn }
	groups, keys := []core.SSHKeyGroup{
		{ID: "keygrp-prod", Name: "生产环境"},
		{ID: "keygrp-stage", Name: "测试环境"},
		{ID: "keygrp-empty", Name: "待整理"},
	}, []core.SSHKeyRecord{
		{ID: "key-prod1", GroupID: "keygrp-prod", Name: "生产应用", Algorithm: "Ed25519", Bits: 256, FingerprintSHA256: "SHA256:productionDemo"},
		{ID: "key-prod2", GroupID: "keygrp-prod", Name: "生产数据库", Algorithm: "Ed25519", Bits: 256, FingerprintSHA256: "SHA256:databaseDemo"},
		{ID: "key-stage", GroupID: "keygrp-stage", Name: "测试应用", Algorithm: "Ed25519", Bits: 256, FingerprintSHA256: "SHA256:stagingDemo"},
		{ID: "key-ungrouped", Name: "临时密钥", Algorithm: "Ed25519", Bits: 256, FingerprintSHA256: "SHA256:ungroupedDemo"},
	}
	for _, group := range groups {
		if _, err := c.Store.SaveSSHKeyGroup(ctx, group); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range keys {
		if _, err := c.Store.SaveSSHKey(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	c.ReloadAllFromDB(ctx)
	assets.RegisterFonts()
	tt := ui.NewTester(c.View, 1150, 800)
	frame := func() {
		tt.Frame()
		tt.Advance(260 * time.Millisecond)
		tt.Frame()
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v; visible: %v", err, tt.Texts())
		}
		frame()
	}
	await := func(finished func() bool) {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for !finished() {
			select {
			case changed := <-dispatch:
				changed()
				frame()
			case <-timeout:
				t.Fatal("key group change did not finish")
			}
		}
	}
	assertCount := func(label string, count int) {
		t.Helper()
		seen := tt.Texts()
		for i := 1; i < len(seen); i++ {
			if seen[i-1] == label && seen[i] == fmt.Sprint(count) {
				return
			}
		}
		t.Fatalf("group %s should show count %d: %v", label, count, seen)
	}
	c.SwitchHubSection(1)
	c.KeysSubTab = 1
	frame()
	assertCount("全部分组", 4)
	assertCount("未分组", 1)
	assertCount("生产环境", 2)
	assertCount("测试环境", 1)
	assertCount("待整理", 0)
	click("生产环境")
	if c.KeysSubTab != 0 || c.KeyGroupView != "keygrp-prod" || !tt.HasText("生产应用") || tt.HasText("测试应用") {
		t.Fatal("desktop sidebar selection did not switch the content filter")
	}
	click("新建密钥分组")
	if !c.KeyGroupEdit.Open {
		t.Fatal("sidebar create action did not open the existing group form")
	}
	c.KeyGroupEdit.Name = "部署验证"
	click("保存")
	await(func() bool { return !c.KeyGroupEdit.Open })
	assertCount("部署验证", 0)
	if c.KeyGroupView == allKeyGroups || c.KeyGroupView == "" || c.keyGroupName(c.KeyGroupView) != "部署验证" {
		t.Fatal("new key group was not selected in both views")
	}

	tt.SetSize(390, 680)
	frame()
	click("导航")
	if !tt.HasText("工作台导航") {
		t.Fatal("compact navigation did not open")
	}
	assertCount("生产环境", 2)
	assertCount("部署验证", 0)
	click("测试环境")
	if tt.HasText("工作台导航") || c.KeyGroupView != "keygrp-stage" || !tt.HasText("测试应用") || tt.HasText("生产应用") {
		t.Fatalf("compact sidebar selection did not close and filter the workspace: %v", tt.Texts())
	}
	for _, label := range []string{"生成密钥", "测试应用", "删除分组"} {
		r, ok := tt.Find(label)
		if !ok || r.W < 36 || r.H > 44 || r.X < 0 || r.X+r.W > 390 {
			t.Fatalf("compact %s is cut off: %+v", label, r)
		}
	}
	click("生成密钥")
	if !c.KeyModal.Open || c.KeyModal.GroupID != "keygrp-stage" {
		t.Fatal("the selected group was not applied to key generation")
	}
	tt.Key(0, ui.KeyEscape)
	frame()
	click("移动")
	if !c.KeyGroupMove.Open {
		t.Fatal("moving the current key is unavailable in the compact layout")
	}
	c.KeyGroupMove.GroupID = "keygrp-prod"
	click("确认移动")
	await(func() bool { return !c.KeyGroupMove.Open })
	if c.KeyGroupView != "keygrp-prod" || !tt.HasText("测试应用") {
		t.Fatal("the navigation and main filter did not follow the moved key")
	}
	click("导航")
	assertCount("测试环境", 0)
	assertCount("生产环境", 3)
	click("新建密钥分组")
	if tt.HasText("工作台导航") || !c.KeyGroupEdit.Open {
		t.Fatal("compact create action did not hand off to the group form")
	}
}
