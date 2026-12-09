package sftp

import (
	"errors"
	"os/exec"
	"sync"
	"testing"
)

type fakeWakeBackend struct {
	acquires, releases     int
	acquireErr, releaseErr error
}

func (b *fakeWakeBackend) acquire() error {
	b.acquires++
	return b.acquireErr
}

func (b *fakeWakeBackend) release() error {
	b.releases++
	return b.releaseErr
}

func (b *fakeWakeBackend) checkCalls(t *testing.T, acquires, releases int) {
	t.Helper()
	if b.acquires != acquires || b.releases != releases {
		t.Errorf("backend calls (acquire, release) = (%d, %d), want (%d, %d)", b.acquires, b.releases, acquires, releases)
	}
}

func checkKeepAwakeCount(t *testing.T, g *KeepAwakeGuard, want int) {
	t.Helper()
	if count, active := g.Count(), g.Active(); count != want || active != (want > 0) {
		t.Errorf("Count(), Active() = %d, %t, want %d, %t", count, active, want, want > 0)
	}
}

func TestKeepAwakeGuardReferenceCounting(t *testing.T) {
	b := &fakeWakeBackend{}
	g := newKeepAwakeGuardWithBackend(b)
	defer g.Close()

	checkKeepAwakeCount(t, g, 0)
	b.checkCalls(t, 0, 0)

	first := g.Acquire()
	checkKeepAwakeCount(t, g, 1)
	b.checkCalls(t, 1, 0)

	second := g.Acquire()
	checkKeepAwakeCount(t, g, 2)
	b.checkCalls(t, 1, 0)

	first()
	checkKeepAwakeCount(t, g, 1)
	b.checkCalls(t, 1, 0)

	second()
	checkKeepAwakeCount(t, g, 0)
	b.checkCalls(t, 1, 1)
}

func TestKeepAwakeGuardReleaseIsIdempotent(t *testing.T) {
	b := &fakeWakeBackend{}
	g := newKeepAwakeGuardWithBackend(b)
	defer g.Close()

	first := g.Acquire()
	first()
	first()
	checkKeepAwakeCount(t, g, 0)
	b.checkCalls(t, 1, 1)

	second := g.Acquire()
	first()
	checkKeepAwakeCount(t, g, 1)
	b.checkCalls(t, 2, 1)

	second()
	second()
	checkKeepAwakeCount(t, g, 0)
	b.checkCalls(t, 2, 2)
}

func TestKeepAwakeGuardConcurrent(t *testing.T) {
	b := &fakeWakeBackend{}
	g := newKeepAwakeGuardWithBackend(b)
	defer g.Close()

	const workers = 100
	var acquired, done sync.WaitGroup
	acquired.Add(workers)
	done.Add(workers)
	start := make(chan struct{})
	releaseAll := make(chan struct{})
	for range workers {
		go func() {
			defer done.Done()
			<-start
			release := g.Acquire()
			acquired.Done()
			<-releaseAll
			release()
			release()
		}()
	}
	close(start)
	acquired.Wait()
	checkKeepAwakeCount(t, g, workers)
	b.checkCalls(t, 1, 0)

	close(releaseAll)
	done.Wait()
	checkKeepAwakeCount(t, g, 0)
	b.checkCalls(t, 1, 1)
}

func TestKeepAwakeGuardClose(t *testing.T) {
	b := &fakeWakeBackend{}
	g := newKeepAwakeGuardWithBackend(b)
	first, second := g.Acquire(), g.Acquire()

	g.Close()
	checkKeepAwakeCount(t, g, 0)
	b.checkCalls(t, 1, 1)

	first()
	second()
	g.Close()
	release := g.Acquire()
	checkKeepAwakeCount(t, g, 0)
	release()
	checkKeepAwakeCount(t, g, 0)
	b.checkCalls(t, 1, 1)
}

func TestKeepAwakeGuardRecordsBackendErrors(t *testing.T) {
	acquireErr := errors.New("acquire failed")
	releaseErr := errors.New("release failed")
	b := &fakeWakeBackend{acquireErr: acquireErr}
	g := newKeepAwakeGuardWithBackend(b)
	defer g.Close()

	release := g.Acquire()
	checkKeepAwakeCount(t, g, 1)
	if err := g.LastError(); !errors.Is(err, acquireErr) {
		t.Errorf("LastError after acquire = %v, want %v", err, acquireErr)
	}
	release()
	checkKeepAwakeCount(t, g, 0)
	if err := g.LastError(); !errors.Is(err, acquireErr) {
		t.Errorf("LastError after successful release = %v, want %v", err, acquireErr)
	}

	b.acquireErr, b.releaseErr = nil, releaseErr
	g.Acquire()()
	checkKeepAwakeCount(t, g, 0)
	b.checkCalls(t, 2, 2)
	if err := g.LastError(); !errors.Is(err, releaseErr) {
		t.Errorf("LastError after failed release = %v, want %v", err, releaseErr)
	}
}

func TestKeepAwakeGuardPlatform(t *testing.T) {
	g := NewKeepAwakeGuard()
	t.Cleanup(g.Close)

	release := g.Acquire()
	checkKeepAwakeCount(t, g, 1)

	// The real backend must clear the assertion even from another goroutine.
	released := make(chan struct{})
	go func() {
		release()
		close(released)
	}()
	<-released
	checkKeepAwakeCount(t, g, 0)
	if err := g.LastError(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			t.Skipf("platform wake helper is unavailable: %v", err)
		}
		t.Fatalf("platform acquire/release: %v", err)
	}

	release = g.Acquire()
	g.Close()
	release()
	checkKeepAwakeCount(t, g, 0)
	if err := g.LastError(); err != nil {
		t.Fatalf("platform acquire/close: %v", err)
	}
}
