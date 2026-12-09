package sftp

import "sync"

// KeepAwakeGuard serializes backend calls. Backends with their own shutdown
// work can implement close() error to release the assertion and tear down.
type wakeBackend interface {
	acquire() error
	release() error
}

// KeepAwakeGuard requests that the system stay awake while transfers are active.
// Its zero value is ready to use. A guard must not be copied after first use.
type KeepAwakeGuard struct {
	mu      sync.Mutex
	backend wakeBackend
	count   int
	closed  bool
	lastErr error
}

// NewKeepAwakeGuard creates a guard for the current platform.
func NewKeepAwakeGuard() *KeepAwakeGuard {
	return newKeepAwakeGuardWithBackend(newPlatformWakeBackend())
}

func newKeepAwakeGuardWithBackend(b wakeBackend) *KeepAwakeGuard {
	return &KeepAwakeGuard{backend: b}
}

// Acquire adds a transfer reference and returns its idempotent release function.
// Backend failures are recorded in LastError and leave the reference usable.
// After Close, Acquire returns a no-op release.
func (g *KeepAwakeGuard) Acquire() func() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return func() {}
	}

	g.count++
	if g.count == 1 {
		if g.backend == nil {
			g.backend = newPlatformWakeBackend()
		}
		g.recordError(g.backend.acquire())
	}

	var once sync.Once
	return func() { once.Do(g.release) }
}

func (g *KeepAwakeGuard) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}

	g.count--
	if g.count == 0 {
		g.recordError(g.backend.release())
	}
}

// Active reports whether any transfers hold a reference.
func (g *KeepAwakeGuard) Active() bool {
	return g.Count() > 0
}

// Count returns the number of outstanding transfer references.
func (g *KeepAwakeGuard) Count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.count
}

// Close releases backend resources and discards outstanding references.
// It is safe to call repeatedly, and existing release functions become no-ops.
func (g *KeepAwakeGuard) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}

	g.closed = true
	if b, ok := g.backend.(interface{ close() error }); ok {
		g.recordError(b.close())
	} else if g.count > 0 {
		g.recordError(g.backend.release())
	}
	g.count = 0
}

// LastError returns the most recent backend error, or nil if none occurred.
func (g *KeepAwakeGuard) LastError() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastErr
}

func (g *KeepAwakeGuard) recordError(err error) {
	if err != nil {
		g.lastErr = err
	}
}
