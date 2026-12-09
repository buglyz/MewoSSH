package workspace

import (
	"context"
	"strings"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/core"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
	gossh "golang.org/x/crypto/ssh"
)

func TestForwardDraftPortsAndEndpoints(t *testing.T) {
	d := newTunnelDraft(core.PortForwardRule{ID: "pf", Name: "Example", BindAddr: "::1", TargetHost: "private.lab", Kind: "R", BindPort: 0, TargetPort: 22, Standalone: true, ConnectionID: "host"})
	r, err := d.rule()
	if err != nil || r.Kind != "R" || !r.Standalone || r.BindPort != 0 || r.BindAddr != "::1" || r.TargetHost != "private.lab" {
		t.Fatalf("failed to round-trip draft: %+v (%v)", r, err)
	}
	d.BindPort = "65536"
	if _, err := d.rule(); err == nil {
		t.Fatal("accepted an out-of-range listening port")
	}
	d.BindPort, d.TargetPort = "1080", "unneeded"
	d.KindIdx = 1
	if r, err := d.rule(); err != nil || r.Kind != "D" || r.TargetPort != 0 || r.TargetHost != "" {
		t.Fatalf("dynamic rule must use only its listening endpoint: %+v (%v)", r, err)
	}
	c := Controller{PrivacyMask: true}
	if got := c.maskEndpoint("administrator", "secret.example", 19122); got != "•••@•••:19122" {
		t.Fatalf("unexpected masked DNS endpoint: %q", got)
	}
	if got := c.maskEndpoint("admin", "2001:db8::52", 2200); got != "•••@•••:2200" {
		t.Fatalf("unexpected masked IPv6 endpoint: %q", got)
	}
	if got := c.forwardRoute(core.PortForwardRule{BindAddr: "127.0.0.1", Kind: "R", TargetHost: "backend.local", TargetPort: 5432}, "[::1]:42000"); got != "远端 [::1]:42000 → 本机 •••:5432" {
		t.Fatalf("unexpected masked reverse route: %q", got)
	}
}

func TestForwardingPresetsHostValidationListenAddressAndDelete(t *testing.T) {
	c, queue := newPhase1TestController(t)
	host, err := c.Store.SaveConnection(t.Context(), core.Connection{Name: "测试主机", Host: "host.example.test", Port: 22, AuthType: core.AuthAgent})
	if err != nil {
		t.Fatal(err)
	}
	c.ReloadAllFromDB(t.Context())
	c.TunnelModal = newTunnelDraft(core.PortForwardRule{})
	tester := newTaskDialogTester(460, 760, func(u *ui.Context, p theme.Palette) {
		ui.Column(u).Fill().Children(func() {
			for _, rule := range c.ForwardRules {
				c.renderForwardRow(u, p, rule)
			}
			if c.TunnelModal.Open {
				c.renderNewTunnelModal(u, p)
			}
		})
	})
	for _, want := range []struct {
		chip, port, target string
		kind               int
	}{
		{"PostgreSQL :5432", "5432", "5432", 0}, {"MySQL :3306", "3306", "3306", 0},
		{"Redis :6379", "6379", "6379", 0}, {"Web :8080", "8080", "8080", 0}, {"SOCKS5 :1080", "1080", "", 1},
	} {
		clickTaskDialogControl(t, tester, want.chip)
		if d := c.TunnelModal; d.BindAddr != "127.0.0.1" || d.BindPort != want.port || d.TargetPort != want.target || d.KindIdx != want.kind {
			t.Fatalf("preset %s produced %+v", want.chip, d)
		}
	}
	clickTaskDialogControl(t, tester, "保存")
	requireTaskDialogTexts(t, tester, "请选择 SSH 主机")
	clickTaskDialogControl(t, tester, "选择 SSH 主机")
	clickTaskDialogControl(t, tester, "测试主机 · host.example.test")
	if c.TunnelModal.ConnectionID != host.ID || c.TunnelModal.KindIdx != 1 {
		t.Fatalf("host choice did not preserve the preset: %+v", c.TunnelModal)
	}
	c.TunnelModal.BindPort = "0"
	clickTaskDialogControl(t, tester, "保存")
	awaitPhase1UI(t, queue, func() bool { return !c.TunnelModal.Busy })
	if c.TunnelModal.Open || len(c.ForwardRules) != 1 || c.ForwardRules[0].ConnectionID != host.ID || c.ForwardRules[0].Kind != "D" {
		t.Fatalf("saved tunnel missing: %+v", c.ForwardRules)
	}
	rule := c.ForwardRules[0]
	// Only the loopback listener is under test; no traffic is sent to SSH.
	if err := c.Tunnels.Start(rule, &gossh.Client{}); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	bound := c.Tunnels.Stats(rule.ID).BoundAddr
	clickTaskDialogControl(t, tester, "复制监听地址")
	if bound == "" || tester.Clipboard() != bound || !strings.HasPrefix(bound, "127.0.0.1:") {
		t.Fatalf("clipboard did not get the actual assigned address: %q / %q", tester.Clipboard(), bound)
	}
	c.Tunnels.Stop(rule.ID)
	tester.Frame()
	clickTaskDialogControl(t, tester, "删除")
	clickTaskDialogControl(t, tester, "取消")
	if len(c.ForwardRules) != 1 {
		t.Fatal("cancel removed the rule")
	}
	clickTaskDialogControl(t, tester, "删除")
	clickTaskDialogControl(t, tester, "删除规则")
	awaitPhase1UI(t, queue, func() bool { return !c.TunnelModal.Busy })
	if rules, err := c.Store.ListPortForwards(t.Context()); err != nil || len(rules) != 0 || len(c.ForwardRules) != 0 {
		t.Fatalf("delete did not persist: %+v (%v)", rules, err)
	}
}

func TestKeyGroupAndForwardControlsUseStableSelections(t *testing.T) {
	ctx := context.Background()
	c, err := NewController(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	dispatch := make(chan func(), 16)
	c.postUITest = func(fn func()) { dispatch <- fn }
	group, err := c.Store.SaveSSHKeyGroup(ctx, core.SSHKeyGroup{Name: "生产密钥"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.SaveSSHKey(ctx, core.SSHKeyRecord{Name: "边缘集群密钥", GroupID: group.ID, Algorithm: "Ed25519"}); err != nil {
		t.Fatal(err)
	}
	host, err := c.Store.SaveConnection(ctx, core.Connection{Name: "Fixture Host", Host: "192.0.2.11", Username: "fixture-login",
		AuthType: core.AuthAgent, Port: 19122, JumpChain: []string{"op@secret.example:8022"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.SavePortForward(ctx, core.PortForwardRule{ConnectionID: host.ID, Name: "db proxy", BindAddr: "::1",
		Kind: "R", TargetHost: "private.example", TargetPort: 5432, AutoStart: true, Standalone: true}); err != nil {
		t.Fatal(err)
	}
	c.ReloadAllFromDB(ctx)
	c.SetPrivacyMask(true)
	assets.RegisterFonts()
	tester := ui.NewTester(c.View, 1150, 800)
	frame := func() {
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
		tester.Frame()
	}
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
		frame()
	}
	awaitChange := func(check func() bool) {
		t.Helper()
		timeout := time.After(2 * time.Second)
		for !check() {
			select {
			case next := <-dispatch:
				next()
				frame()
			case <-timeout:
				t.Fatal("timed out waiting for the workspace update")
			}
		}
	}
	frame()
	addr, okAddr := tester.Find("•••@192.•••.11:19122")
	route, okRoute := tester.Find("本机")
	if !okAddr || !okRoute || addr.X+addr.W > route.X || addr.Y > route.Y+route.H || route.Y > addr.Y+addr.H {
		t.Fatalf("endpoint and route cells overlap or are missing: %+v (%v), %+v (%v)", addr, okAddr, route, okRoute)
	}
	for _, label := range tester.Texts() {
		if strings.Contains(label, "192.0.2.11") || strings.Contains(label, "fixture-login") || strings.Contains(label, "secret.example") {
			t.Fatalf("privacy leak: %q", label)
		}
	}
	tester.SetSize(860, 540)
	frame()
	port, okPort := tester.Find(":19122")
	status, okStatus := tester.Find("待连接")
	if !okPort || !okStatus || port.X+port.W > status.X {
		t.Fatalf("the forwarding port is clipped at the minimum window size: %+v, %+v", port, status)
	}
	tester.SetSize(1150, 800)
	c.SwitchHubSection(1)
	frame()
	if !tester.HasText("边缘集群密钥") || !tester.HasText("全部分组") {
		t.Fatal("grouped key or filter missing")
	}
	filter, ok := tester.Find("筛选分组")
	if !ok {
		t.Fatal("missing key group filter")
	}
	tester.ClickAt(filter.X+12, filter.Y+filter.H+16)
	frame()
	tester.Key(0, ui.KeyDown)
	tester.Key(0, ui.KeyDown)
	tester.Key(0, ui.KeyEnter)
	frame()
	if c.KeyGroupView != group.ID || !tester.HasText("重命名") || !tester.HasText("删除分组") {
		t.Fatalf("group picker failed: selected %q", c.KeyGroupView)
	}
	click("移动")
	if !c.KeyGroupMove.Open || c.KeyGroupMove.GroupID != group.ID {
		t.Fatal("move dialog lost the key's current group")
	}
	c.KeyGroupMove.GroupID = ""
	click("确认移动")
	awaitChange(func() bool { return !c.KeyGroupMove.Open })
	keys, err := c.Store.ListSSHKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].GroupID != "" {
		t.Fatalf("group move was not persisted: %+v (%v)", keys, err)
	}
	c.SwitchHubSection(2)
	frame()
	click("编辑")
	if c.TunnelModal.KindIdx != 2 || c.TunnelModal.ConnectionID != host.ID || !c.TunnelModal.AutoStart || !c.TunnelModal.Standalone {
		t.Fatalf("forward editor lost saved fields: %+v", c.TunnelModal)
	}
	if !tester.HasText("SSH 服务端监听地址") || !tester.HasText("本机目标地址") {
		t.Fatal("reverse forwarding endpoint labels are missing")
	}
	click("随主机连接自动开启")
	c.TunnelModal.BindPort = "100000"
	click("保存")
	if !c.TunnelModal.Open || !tester.HasText("监听端口应为 0–65535") {
		t.Fatal("the form lost the draft after a validation failure")
	}
	c.TunnelModal.BindPort = "43000"
	click("保存")
	awaitChange(func() bool { return !c.TunnelModal.Open })
	rules, err := c.Store.ListPortForwards(ctx)
	if err != nil || len(rules) != 1 || rules[0].BindPort != 43000 || rules[0].AutoStart || !rules[0].Standalone {
		t.Fatalf("forward edit was not persisted: %+v (%v)", rules, err)
	}
}
