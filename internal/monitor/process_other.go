//go:build !windows

package monitor

import "context"

func listLocalProcesses(ctx context.Context) (ProcessList, error) {
	return (ProcessTarget{Local: true}).posixList(ctx)
}

func endLocalProcess(ctx context.Context, p Process) error {
	return (ProcessTarget{Local: true}).posixEnd(ctx, p)
}
