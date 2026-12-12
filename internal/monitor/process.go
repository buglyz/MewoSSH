package monitor

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"mewossh/internal/core"

	gossh "golang.org/x/crypto/ssh"
)

// Process data is requested only while the operator inspects the process table.
// Keep the existing top lists (including their CLI/MCP JSON shape) independent.
type Process struct {
	core.ProcessMetric
	Start                     string
	CPUUnknown, MemoryUnknown bool
}

type ProcessList struct {
	Items            []Process
	Truncated        bool
	HasCounts        bool
	Running, Zombies int
}

type ProcessTarget struct {
	Local  bool
	Client *gossh.Client
}

const processLimit = 4096

var (
	ErrProcessChanged     = errors.New("process has exited or its identity changed")
	ErrProcessDenied      = errors.New("process is protected or permission denied")
	ErrProcessPending     = errors.New("termination requested; process still running")
	ErrProcessUnavailable = errors.New("process information unavailable")
)

func (t ProcessTarget) CanEnd(p Process) bool {
	if p.PID <= 1 || p.PID > math.MaxInt32 || p.Start == "" || p.Command == "" {
		return false
	}
	if t.Local {
		return t.Client == nil && p.PID != os.Getpid() && (runtime.GOOS != "windows" || p.PID > 4)
	}
	return t.Client != nil
}

func (t ProcessTarget) List(ctx context.Context) (ProcessList, error) {
	ctx, cancel := context.WithTimeout(ctx, detailTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return ProcessList{}, err
	}
	if t.Local {
		if t.Client != nil {
			return ProcessList{}, ErrProcessUnavailable
		}
		return listLocalProcesses(ctx)
	}
	return t.posixList(ctx)
}

func (t ProcessTarget) End(ctx context.Context, p Process) error {
	if !t.CanEnd(p) {
		return ErrProcessDenied
	}
	ctx, cancel := context.WithTimeout(ctx, detailTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.Local {
		return endLocalProcess(ctx, p)
	}
	return t.posixEnd(ctx, p)
}

func (t ProcessTarget) run(ctx context.Context, command, input string, limit int) (string, error) {
	out := &detailOutput{limit: limit}
	var err error
	switch {
	case t.Local:
		cmd := exec.CommandContext(ctx, "sh", "-c", command)
		cmd.Stdin, cmd.Stdout = strings.NewReader(input), out
		cmd.WaitDelay = 100 * time.Millisecond
		err = cmd.Run()
	case t.Client != nil:
		err = runRemoteProbe(ctx, t.Client, command, strings.NewReader(input), out)
	default:
		return "", ErrProcessUnavailable
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return out.String(), err
}

const psLocale = `unset LC_ALL
export LC_TIME=C LC_NUMERIC=C TZ=UTC0
`

func processListScript() string {
	// lstart is available on both BSD and procps. comm excludes argument lists.
	return psLocale + fmt.Sprintf(`ps -A -o pid=,user=,pcpu=,pmem=,stat=,lstart=,comm= 2>/dev/null | head -n %d`, processLimit+1)
}

func (t ProcessTarget) posixList(ctx context.Context) (ProcessList, error) {
	const limit = 1 << 20
	raw, err := t.run(ctx, processListScript(), "", limit)
	if err != nil {
		return ProcessList{}, err
	}
	out := ProcessList{Truncated: len(raw) >= limit}
	if out.Truncated {
		raw = raw[:max(0, strings.LastIndexByte(raw, '\n'))]
	}
	for line := range strings.SplitSeq(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 11 {
			continue
		}
		id, e1 := strconv.ParseInt(f[0], 10, 32)
		cpu, e2 := strconv.ParseFloat(f[2], 64)
		mem, e3 := strconv.ParseFloat(f[3], 64)
		start := strings.Join(f[5:10], " ")
		_, e4 := time.Parse("Mon Jan 2 15:04:05 2006", start)
		if e1 != nil || id <= 0 || e2 != nil || e3 != nil || e4 != nil || !(cpu >= 0 && cpu < math.MaxFloat64 && mem >= 0 && mem <= 100) {
			continue
		}
		if len(out.Items) == processLimit {
			out.Truncated = true
			break
		}
		switch f[4][0] {
		case 'R':
			out.Running++
		case 'Z':
			out.Zombies++
		}
		out.Items = append(out.Items, Process{ProcessMetric: core.ProcessMetric{
			PID: int(id), User: f[1], CPUPct: cpu, MemPct: mem, Command: strings.Join(f[10:], " "),
		}, Start: start})
	}
	out.HasCounts = !out.Truncated
	if len(out.Items) == 0 {
		return out, ErrProcessUnavailable
	}
	return out, nil
}

// No process-provided string is inserted into the shell program. Compare the
// sampled start time and executable immediately before signaling one PID.
const endProcessScript = psLocale + `
IFS= read -r pid || exit 1
IFS= read -r expected || exit 1
case "$pid" in ''|*[!0-9]*|0|1) exit 1 ;; esac
identity() {
  ps -p "$pid" -o lstart=,comm= 2>/dev/null | awk 'NF { $1=$1; print; exit }'
}
if [ "$(identity)" != "$expected" ]; then echo changed; exit 0; fi
if ! kill -TERM "$pid" 2>/dev/null; then echo denied; exit 0; fi
sleep 1
if [ "$(identity)" != "$expected" ]; then echo ended; exit 0; fi
case "$(ps -p "$pid" -o stat= 2>/dev/null)" in *Z*) echo ended ;; *) echo pending ;; esac
`

func (t ProcessTarget) posixEnd(ctx context.Context, p Process) error {
	expected := p.Start + " " + p.Command
	if strings.ContainsAny(expected, "\r\n\x00") {
		return ErrProcessChanged
	}
	output, err := t.run(ctx, endProcessScript, strconv.Itoa(p.PID)+"\n"+expected+"\n", 256)
	if err != nil {
		return err
	}
	switch strings.TrimSpace(output) {
	case "ended":
		return nil
	case "changed":
		return ErrProcessChanged
	case "denied":
		return ErrProcessDenied
	case "pending":
		return ErrProcessPending
	}
	return ErrProcessUnavailable
}
