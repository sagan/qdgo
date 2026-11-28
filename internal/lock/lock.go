package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

type FileLock struct {
	path string
	file *os.File
}

// Acquire acquires an exclusive non-blocking advisory lock on <dir>/qdgo.lock.
func Acquire(dir string) (*FileLock, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir %q: %w", dir, err)
	}
	lockPath := filepath.Join(dir, "qdgo.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file %q: %w", lockPath, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, fmt.Errorf("another qdgo instance is already running for data dir %q (lock: %s)", dir, lockPath)
		}
		return nil, fmt.Errorf("flock %q: %w", lockPath, err)
	}
	return &FileLock{path: lockPath, file: f}, nil
}

func (l *FileLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	err := l.file.Close()
	l.file = nil
	return err
}
