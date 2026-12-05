package workspace

import (
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

func TestServerInfoSectionsRefreshAndPrivacy(t *testing.T) {
	tab := &SessionTab{
		Title: "prod.private.example", State: SessionConnected, RTTText: "19ms",
		ConnCfg: core.Connection{Username: "svc", Host: "prod.private.example", Port: 2222},
		Metrics: core.HostMetricsSnapshot{
			Hostname: "host.private.example", PrettyOS: "Ubuntu", UpdatedAt: 100,
			CPUAvailable: true, MemUsedBytes: 1024, MemTotalBytes: 2048,
			NetAvailable: true, NetRateReady: true,
			Disks: []core.DiskMountSnapshot{{Mount: "/", Filesystem: "/dev/sda1", UsedBytes: 1024, TotalBytes: 8192}},
		},
		metricRefresh: make(chan struct{}, 1),
	}
	c := &Controller{Sessions: []*SessionTab{tab}, ActiveTabIdx: 1, ServerInfoModalOpen: true, PrivacyMask: true}
	tester := ui.NewTester(func(u *ui.Context) {
		p := theme.Apply(u, true)
		if c.ServerInfoModalOpen {
			c.renderServerInfoModal(u, p)
		}
	}, 860, 540)
	tester.SetZoom(1.5)
	tester.Frame()
	tester.Advance(250 * time.Millisecond)
	tester.Frame()
	for _, s := range tester.Texts() {
		if strings.Contains(s, ".private.example") || strings.Contains(s, "svc@") {
			t.Fatalf("unmasked server details: %q", s)
		}
	}
	if text := c.formatServerSummaryText(tab); strings.Contains(text, ".private.example") || !strings.Contains(text, "•••@•••:2222") {
		t.Fatalf("copied data must use the same privacy mode: %q", text)
	}
	tester.Click("存储挂载")
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("/dev/sda1") {
		t.Fatal("storage tab should display the sampled filesystem")
	}
	tester.Click("网络流量")
	tester.Frame()
	tester.Advance(220 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("累计接收") || !tester.HasText("握手延迟") {
		t.Fatal("network tab should display totals and SSH handshake latency")
	}
	tester.Click("刷新")
	tester.Frame()
	if !tab.RefreshingVitals || len(tab.metricRefresh) != 1 || canRefreshMetrics(tab) {
		t.Fatal("refresh must queue a single sample and disable the action until it finishes")
	}
	tester.Click("关闭")
	tester.Frame()
	if c.ServerInfoModalOpen {
		t.Fatal("footer close action must dismiss the server information")
	}
}
