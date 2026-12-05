package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mewossh/assets"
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
