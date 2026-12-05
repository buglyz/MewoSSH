package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mewossh/assets"
	"mewossh/internal/core"
	mewosftp "mewossh/internal/sftp"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestSFTPSelectionDoubleClickAndCreateFolder(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "部署配置")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "service.log")
	if err := os.WriteFile(file, []byte("started\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := mewosftp.ListLocalDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	tab := &SessionTab{ID: "sftp-test", IsLocal: true, LocalCWD: dir, RemoteCWD: dir, RemoteFiles: items}
	dispatch := make(chan func(), 16)
	ctrl := &Controller{SftpRightSide: true, closed: make(chan struct{}), postUITest: func(fn func()) { dispatch <- fn }}
	defer close(ctrl.closed)
	assets.RegisterFonts()
	tt := ui.NewTester(func(u *ui.Context) {
		p := theme.Apply(u, true)
		ctrl.renderSftpSheet(u, p, tab, true)
		ctrl.renderAllModals(u, p)
	}, 360, 300)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		rect, ok := tt.Find(label)
		if !ok || rect.W < 8 || rect.H < 8 || rect.X < 0 || rect.X+rect.W > 360 {
			t.Fatalf("找不到完整控件 %q: %+v, 可见元素 %v", label, rect, tt.Texts())
		}
		tt.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
		tt.Frame()
	}
	click("部署配置")
	if tab.localFilePane.selectedPath != sub || tab.LocalCWD != dir || tab.localFilePane.loading {
		t.Fatal("单击目录应仅选择该目录")
	}
	click("部署配置")
	waitSFTP(t, tt, dispatch, func() bool { return tab.LocalCWD == sub && !tab.localFilePane.loading })
	tt.Frame()
	if !tt.HasText("service.log") {
		t.Fatal("双击目录后未读取目标文件")
	}
	click("service.log")
	if tab.localFilePane.selectedPath != file || ctrl.StageMode == 2 {
		t.Fatal("单击文件应仅选择该文件")
	}
	click("service.log")
	waitSFTP(t, tt, dispatch, func() bool { return tab.Editor != nil && ctrl.StageMode == 2 })
	if tab.Editor.FilePath != file {
		t.Fatalf("双击打开了错误文件: %s", tab.Editor.FilePath)
	}

	click("新建文件夹")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("名称") || !tt.HasText("创建") {
		t.Fatalf("工具栏未打开创建对话框: %v", tt.Texts())
	}
	tt.Type("上线记录")
	tt.Frame()
	click("创建")
	waitSFTP(t, tt, dispatch, func() bool { return !ctrl.SFTPPromptModal.Open && !tab.localFilePane.loading })
	created := filepath.Join(sub, "上线记录")
	if info, err := os.Stat(created); err != nil || !info.IsDir() || !tt.HasText("上线记录") {
		t.Fatalf("未创建并重读目录: %v, %v", info, err)
	}
	click("新建文件夹")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	tt.Type("上线记录")
	tt.Frame()
	click("创建")
	waitSFTP(t, tt, dispatch, func() bool { return ctrl.SFTPPromptModal.Error != "" })
	if !ctrl.SFTPPromptModal.Open || ctrl.SFTPPromptModal.InputName != "上线记录" {
		t.Fatal("重名失败应保留对话框和输入")
	}
	click("关闭")
	if ctrl.SFTPPromptModal.Open {
		t.Fatal("右上角关闭按钮未关闭对话框")
	}
}

func TestSFTPVirtualRowsAndNarrowToolbar(t *testing.T) {
	items := make([]mewosftp.FileEntry, 5000)
	for i := range items {
		it := fmt.Sprintf("部署配置文件-%04d.ini", i)
		items[i] = mewosftp.FileEntry{Name: it, FullPath: "/srv/" + it, IsCode: true,
			PermText: "-rw-r--r--", ModText: "10:15", SizeText: "128 B"}
	}
	items[0].IsDir = true
	items[0].Name = "部署配置目录"
	items[0].FullPath = "/srv/部署配置目录"
	tab := &SessionTab{ID: "sftp-narrow", RemoteCWD: "/srv/long-working-directory/config/releases/current", RemoteFiles: items}
	ctrl := &Controller{SftpRightSide: true}
	assets.RegisterFonts()
	tt := ui.NewTester(func(u *ui.Context) {
		p := theme.Apply(u, true)
		ctrl.renderSftpSheet(u, p, tab, true)
	}, 360, 315)
	tt.Frame()
	for _, label := range []string{"上级目录", "新建文件夹", "新建文件", "上传文件", "上传目录", "刷新目录", "双栏", "停靠到底部"} {
		if r, ok := tt.Find(label); !ok || r.W < 27 || r.H < 27 || r.X < 0 || r.X+r.W > 360 {
			t.Fatalf("窄面板工具栏控件越界: %q %+v", label, r)
		}
	}
	rendered := 0
	for _, label := range tt.Texts() {
		if strings.Contains(label, ".ini") {
			rendered++
		}
	}
	if rendered < 3 || rendered > 25 || tt.HasText("4999.ini") {
		t.Fatalf("5000 项目录应只构建视口附近的行，当前构建 %d 行", rendered)
	}
	headerBefore, _ := tt.Find("大小")
	tab.remoteFilePane.loading = true
	tt.Frame()
	headerDuring, _ := tt.Find("大小")
	if headerBefore != headerDuring || !tt.HasText("正在刷新目录") {
		t.Fatal("刷新反馈应就地更新工具栏，保持表头位置")
	}
}

func TestSFTPInitialReadFailureDistinguishesEmptyDirectory(t *testing.T) {
	tab := &SessionTab{ID: "sftp-open-error", RemoteCWD: "/unavailable",
		SFTPSvc: &mewosftp.Service{}, SFTPError: "permission denied"}
	ctrl := &Controller{SftpRightSide: true}
	tt := ui.NewTester(func(u *ui.Context) {
		ctrl.renderSftpSheet(u, theme.Apply(u, true), tab, true)
	}, 420, 315)
	tt.Frame()
	if !tt.HasText("读取目录失败") || tt.HasText("此文件夹为空") {
		t.Fatalf("expected failed read to have its own state: %v", tt.Texts())
	}
	tab.SFTPError = ""
	tt.Frame()
	if !tt.HasText("此文件夹为空") {
		t.Fatalf("expected successfully read empty directory: %v", tt.Texts())
	}
}

func TestSFTPDockFollowsAvailableWorkspaceWidth(t *testing.T) {
	for _, w := range []int{390, 480, 680, 950, 1200} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			tab := &SessionTab{ID: "sftp-dock", IsLocal: true, LocalCWD: "."}
			ctrl := &Controller{ShowWing: true}
			tt := ui.NewTester(func(u *ui.Context) {
				ctrl.renderSFTPToolbar(u, theme.Apply(u, true), tab, false)
			}, w, 240)
			tt.Frame()
			_, shown := tt.Find("停靠到右侧")
			if shown != (w == 1200) {
				t.Fatalf("宽度 %d 的右侧停靠入口状态不正确：%v", w, tt.Texts())
			}
			if !tt.HasText("新建文件夹") {
				t.Fatal("新建文件夹入口应保持可用")
			}
			if shown {
				if err := tt.Click("停靠到右侧"); err != nil || !ctrl.SftpRightSide {
					t.Fatalf("桌面停靠按钮不可操作：%v", err)
				}
			}
		})
	}
}

func waitSFTP(t *testing.T, tt *ui.Tester, dispatch <-chan func(), done func() bool) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for !done() {
		select {
		case fn := <-dispatch:
			fn()
		case <-deadline.C:
			t.Fatalf("文件操作未完成: %v", tt.Texts())
		}
	}
	tt.Frame()
}

func TestCompactSFTPHasTouchActionsForBothSites(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, "本机配置.ini")
	if err := os.WriteFile(filename, []byte("mode=dev\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := mewosftp.ListLocalDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	tab := &SessionTab{ID: "sftp-phone", LocalCWD: dir, RemoteCWD: "/opt/project",
		LocalFiles: items, LocalMenus: make([]bool, len(items))}
	ctrl := &Controller{DualPaneSFTP: true, closed: make(chan struct{})}
	defer close(ctrl.closed)
	tt := ui.NewTester(func(u *ui.Context) {
		p := theme.Apply(u, true)
		ctrl.renderSftpSheet(u, p, tab, false)
		ctrl.renderAllModals(u, p)
	}, 480, 640)
	tt.Frame()
	touch := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok || r.W < 40 || r.H < 40 || r.X < 0 || r.X+r.W > 480 {
			t.Fatalf("控件 %q 无完整触屏命中区：%+v / %v", label, r, tt.Texts())
		}
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
	}
	if tt.HasText("本机配置.ini") || !tt.HasText("上传目录") {
		t.Fatal("远端应为紧凑文件区的默认页")
	}
	touch("本机")
	if !tt.HasText("本机配置.ini") || tt.HasText("上传目录") {
		t.Fatalf("切换到本机后仍混有远端工具：%v", tt.Texts())
	}
	touch("文件操作：本机配置.ini")
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("编辑本机文件") || !tt.HasText("上传至远端") || tab.localFilePane.selectedPath != filename {
		t.Fatalf("触屏文件菜单没有呈现可用动作：%v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	touch("新建文件夹")
	if ctrl.SFTPPromptModal == nil || ctrl.SFTPPromptModal.IsRemote || ctrl.SFTPPromptModal.Dir != dir {
		t.Fatal("本机页创建目录没有绑定正确路径")
	}
}

func TestEditorExplicitOverwriteKeepsLatestExternalChanges(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, "本机配置.ini")
	other := filepath.Join(dir, "另一个.ini")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filename, "port=80\r\n")
	write(other, "port=90\n")
	dispatch := make(chan func(), 16)
	ctrl := &Controller{closed: make(chan struct{}), postUITest: func(fn func()) { dispatch <- fn }}
	defer close(ctrl.closed)
	tab := &SessionTab{ID: "editor-phone", IsLocal: true, LocalCWD: dir}
	tt := ui.NewTester(func(u *ui.Context) { ctrl.renderEditorPane(u, theme.Apply(u, true), tab) }, 480, 650)
	ctrl.OpenFileInEditor(tab, mewosftp.FileEntry{Name: "本机配置.ini", FullPath: filename}, false)
	waitSFTP(t, tt, dispatch, func() bool { return tab.Editor != nil })
	ed := tab.Editor
	ed.EditBuf.Set("port=82\n")
	tt.Frame()
	ctrl.OpenFileInEditor(tab, mewosftp.FileEntry{Name: "另一个.ini", FullPath: other}, false)
	if tab.Editor != ed || tab.EditorLoading {
		t.Fatal("打开另一文件覆盖了尚未保存的编辑")
	}
	write(filename, "port=81\r\n")
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, tt, dispatch, func() bool { return ed.HasConflict && !ed.Saving })
	if !tt.HasText("确认覆盖") || !ed.ShowDiff {
		t.Fatalf("应在窄屏显示冲突确认和差异：%v", tt.Texts())
	}
	ctrl.SaveActiveEditor(tab, false)
	if ed.Saving {
		t.Fatal("普通保存快捷键自动确认了覆盖")
	}
	write(filename, "port=83\r\n")
	if err := tt.Click("确认覆盖"); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, tt, dispatch, func() bool { return ed.reviewedContent == "port=83\r\n" && !ed.Saving })
	if err := tt.Click("确认覆盖"); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, tt, dispatch, func() bool { return !ed.HasConflict && !ed.Saving && !tab.localFilePane.loading })
	if got, err := os.ReadFile(filename); err != nil || string(got) != "port=82\r\n" || ed.EditBuf.Modified() {
		t.Fatalf("复核后未按原文件行尾保存：%q (%v)", got, err)
	}
}

func TestTransferQueueKeepsFailuresAndReachesOlderActiveWork(t *testing.T) {
	ctrl := &Controller{ShowTransfers: true}
	for i := range 8 {
		id := fmt.Sprintf("transfer-%d", i)
		ctrl.Transfers = append(ctrl.Transfers, core.TransferItem{
			ID: id, LocalPath: id + ".ini", HostName: "测试会话", Status: core.TransferDone,
		})
	}
	ctrl.Transfers = append(ctrl.Transfers,
		core.TransferItem{ID: "failure", LocalPath: "failure.ini", Status: core.TransferFailed},
		core.TransferItem{ID: "older", LocalPath: "older.ini", Status: core.TransferRunning},
	)
	tt := ui.NewTester(func(u *ui.Context) {
		p := theme.Apply(u, true)
		ui.Row(u).FillWidth().Justify(ui.End).Padding(8).Children(func() {
			a := ui.ButtonBase(u.Key("xf-anchor")).Size(44, 44)
			ctrl.renderAnchoredTransferPopover(u, p, a)
		})
	}, 480, 660)
	tt.Frame()
	tt.Advance(280 * time.Millisecond)
	tt.Frame()
	if tt.HasText("older.ini") {
		t.Fatal("传输队列应先呈现视口内的条目")
	}
	r, ok := tt.Find("↑ transfer-0.ini")
	if !ok {
		t.Fatalf("初始传输不可见: %v", tt.Texts())
	}
	tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 1000)
	tt.Advance(280 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("older.ini") || !tt.HasText("暂停传输") {
		t.Fatalf("滚动后未出现较早的活动任务: %v", tt.Texts())
	}
	if err := tt.Click("清理已结束"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(ctrl.Transfers) != 2 || !tt.HasText("重试传输") {
		t.Fatalf("清理删除了失败或活动任务: %v", tt.Texts())
	}
}
