//go:build unix

package worker

import (
	"fmt"
	"os"
	"syscall"
)

func lockStateFile(path string) (func(), error) {
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("worker state already in use: %w", err)
	}
	return func() { _ = lock.Close() }, nil
}
