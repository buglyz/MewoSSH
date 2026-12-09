//go:build !windows

package monitor

import (
	"context"
	"os/exec"
	"slices"
	"time"

	"mewossh/internal/core"
)

const localDetailQuickTimeout = detailTimeout

func collectLocalDetailBasics() core.ServerDetailSnapshot {
	return localDetailBasics(time.Now())
}

func collectLocalDetailExtras(ctx context.Context, base core.ServerDetailSnapshot, includeEgress bool) core.ServerDetailSnapshot {
	egress := make(chan localEgressResult, 2)
	if includeEgress {
		go func() { egress <- collectLocalEgress(ctx, true) }()
		go func() { egress <- collectLocalEgress(ctx, false) }()
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", detailProbe)
	cmd.WaitDelay = 80 * time.Millisecond
	var output detailOutput
	cmd.Stdout = &output
	err := cmd.Run()
	d := ParseServerDetailOutput(output.String(), time.Now())
	if err != nil && d.ErrorNote == "" {
		d.ErrorNote = "部分本机详情未采集完成"
	}
	if d.SystemTime == "" {
		d.SystemTime, d.Timezone = base.SystemTime, base.Timezone
	}
	counters := d.Interfaces
	d.Interfaces = slices.Clone(base.Interfaces)
	for _, i := range counters {
		if index := slices.IndexFunc(d.Interfaces, func(n core.NetInterfaceInfo) bool { return n.Name == i.Name }); index >= 0 {
			d.Interfaces[index].RxBytes, d.Interfaces[index].TxBytes = i.RxBytes, i.TxBytes
		}
	}
	if includeEgress {
		for range 2 {
			select {
			case r := <-egress:
				r.apply(&d)
			case <-ctx.Done():
				return d
			}
		}
	}
	return d
}
