//go:build windows

package sftp

import (
	"errors"
	"fmt"
	"runtime"

	"golang.org/x/sys/windows"
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

var procSetThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

type windowsWakeCommand uint8

const (
	windowsWakeAcquire windowsWakeCommand = iota
	windowsWakeRelease
	windowsWakeClose
)

type windowsWakeBackend struct {
	commands chan windowsWakeCommand
	results  chan error
	done     chan struct{}
}

func newPlatformWakeBackend() wakeBackend {
	return &windowsWakeBackend{}
}

func (b *windowsWakeBackend) acquire() error {
	if b.commands == nil {
		// LazyProc.Call panics when the procedure cannot be resolved.
		if err := procSetThreadExecutionState.Find(); err != nil {
			return fmt.Errorf("sftp: resolve SetThreadExecutionState: %w", err)
		}
		b.commands = make(chan windowsWakeCommand)
		b.results = make(chan error)
		b.done = make(chan struct{})
		go runWindowsWakeThread(b.commands, b.results, b.done)
	}
	return b.send(windowsWakeAcquire)
}

func (b *windowsWakeBackend) release() error {
	if b.commands == nil {
		return nil
	}
	return b.send(windowsWakeRelease)
}

func (b *windowsWakeBackend) close() error {
	if b.commands == nil {
		return nil
	}
	err := b.send(windowsWakeClose)
	<-b.done
	b.commands, b.results, b.done = nil, nil, nil
	return err
}

func (b *windowsWakeBackend) send(cmd windowsWakeCommand) error {
	b.commands <- cmd
	return <-b.results
}

func runWindowsWakeThread(commands <-chan windowsWakeCommand, results chan<- error, done chan<- struct{}) {
	// Execution state belongs to the calling OS thread, including when cleared.
	runtime.LockOSThread()
	defer close(done)
	defer runtime.UnlockOSThread()

	for {
		cmd := <-commands
		flags := uintptr(esContinuous)
		if cmd == windowsWakeAcquire {
			flags |= esSystemRequired
		}
		var err error
		if previous, _, _ := procSetThreadExecutionState.Call(flags); previous == 0 {
			err = errors.New("sftp: SetThreadExecutionState failed")
		}
		results <- err
		if cmd == windowsWakeClose {
			return
		}
	}
}
