//go:build !windows && !darwin

package sftp

type noopWakeBackend struct{}

func newPlatformWakeBackend() wakeBackend {
	return noopWakeBackend{}
}

func (noopWakeBackend) acquire() error { return nil }
func (noopWakeBackend) release() error { return nil }
