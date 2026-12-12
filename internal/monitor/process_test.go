package monitor

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mewossh/internal/core"

	gossh "golang.org/x/crypto/ssh"
)

func TestProcessActionGuards(t *testing.T) {
	target := ProcessTarget{Local: true}
	for _, id := range []int{-12, 0, 1, os.Getpid()} {
		process := Process{ProcessMetric: core.ProcessMetric{PID: id, Command: "sample"}, Start: "sample"}
		if target.CanEnd(process) {
			t.Fatalf("unsafe PID %d", id)
		}
	}
	p := Process{ProcessMetric: core.ProcessMetric{PID: 2570, Command: "sample"}}
	if target.CanEnd(p) {
		t.Fatal("missing identity")
	}
	if _, err := (ProcessTarget{}).List(t.Context()); !errors.Is(err, ErrProcessUnavailable) {
		t.Fatal("missing SSH fell back to local")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p.Start = "sample"
	if err := target.End(ctx, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled end: %v", err)
	}
}

func TestProcessSSHInputAndStatus(t *testing.T) {
	const processName = "test $HOME; not-a-command"
	commands := make(chan string, 1)
	work := make(chan string, 1)
	target := ProcessTarget{Client: loopbackProbeClient(t, func(ch gossh.Channel, cmd string) {
		if cmd == endProcessScript {
			data, _ := io.ReadAll(ch)
			work <- string(data)
			_, _ = io.WriteString(ch, "denied\n")
			return
		}
		commands <- cmd
		_, _ = io.WriteString(ch, " 23 demo 9.5 0.0 R+ Wed Dec  2 00:02:03 2026 "+processName+"\n")
	})}
	list, err := target.List(t.Context())
	if err != nil || len(list.Items) != 1 || list.Items[0].Command != processName || !list.HasCounts || list.Running != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if err = target.End(t.Context(), list.Items[0]); !errors.Is(err, ErrProcessDenied) {
		t.Fatalf("denied end: %v", err)
	}
	input := <-work
	if !strings.Contains(<-commands, "lstart=") || input != "23\nWed Dec 2 00:02:03 2026 "+processName+"\n" {
		t.Fatal("identity not supplied through standard input")
	}
}

func TestProcessSSHStopsOnlyFixture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX ps and sh")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, "sleep", "25")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := child.Process.Pid
	done := make(chan struct{})
	go func() { _ = child.Wait(); close(done) }()
	defer func() { cancel(); <-done }()
	target := ProcessTarget{Client: loopbackProbeClient(t, func(ch gossh.Channel, cmd string) {
		// Only run the built-in probes, and only for the child just started.
		var probe *exec.Cmd
		switch cmd {
		case endProcessScript:
			input, _ := io.ReadAll(ch)
			if !strings.HasPrefix(string(input), strconv.Itoa(pid)+"\n") {
				return
			}
			probe = exec.CommandContext(ctx, "sh", "-c", endProcessScript)
			probe.Stdin = strings.NewReader(string(input))
		default:
			if cmd != processListScript() {
				return
			}
			probe = exec.CommandContext(ctx, "sh", "-c", processListScript())
		}
		probe.Stdout = ch
		_ = probe.Run()
	})}
	list, err := target.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list.Items, func(p Process) bool { return p.PID == pid })
	if i < 0 {
		t.Fatalf("child missing in %d processes", len(list.Items))
	}
	p := list.Items[i]
	stale := p
	stale.Start = "incorrect start"
	if err := target.End(ctx, stale); !errors.Is(err, ErrProcessChanged) {
		t.Fatalf("stale identity: %v", err)
	}
	select {
	case <-done:
		t.Fatal("stale identity terminated process")
	default:
	}
	if err := target.End(ctx, p); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("child still running")
	}
	if _, err := target.List(ctx); err != nil {
		t.Fatalf("SSH not usable after stop: %v", err)
	}
}
