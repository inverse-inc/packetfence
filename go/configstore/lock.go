package configstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ErrLockTimeout is returned when the config file stays locked by another
// writer for longer than the lock timeout
var ErrLockTimeout = errors.New("timeout while waiting for the configuration lock")

const lockPollInterval = 50 * time.Millisecond

// lockFileName is the lock file of a config file, the same one as
// pf::ConfigStore::_flock_config_file so Go and Perl writers exclude each other
func lockFileName(dir, file string) string {
	return filepath.Join(dir, "configstore"+strings.ReplaceAll(file, "/", "_")+".lock")
}

type fileLock struct {
	f *os.File
}

// lockFile takes an exclusive flock on the lock file, polling until timeout
func lockFile(ctx context.Context, name string, timeout time.Duration) (*fileLock, error) {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0664)
	if err != nil {
		return nil, fmt.Errorf("unable to open %s: %w", name, err)
	}

	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &fileLock{f: f}, nil
		}

		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, fmt.Errorf("unable to lock %s: %w", name, err)
		}

		if !time.Now().Before(deadline) {
			f.Close()
			return nil, ErrLockTimeout
		}

		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(lockPollInterval):
		}
	}
}

// unlock releases the lock, closing the file drops the flock
func (l *fileLock) unlock() {
	if l != nil && l.f != nil {
		l.f.Close()
		l.f = nil
	}
}
