//go:build windows

package worker

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
)

var (
	kernel32       = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx = kernel32.NewProc("LockFileEx")
	procUnlockFile = kernel32.NewProc("UnlockFileEx")
)

func lockStateFile(path string) (func(), error) {
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var overlapped syscall.Overlapped
	r1, _, callErr := procLockFileEx.Call(
		lock.Fd(),
		uintptr(lockfileExclusiveLock|lockfileFailImmediately),
		0,
		1,
		0,
		uintptr(unsafe.Pointer(&overlapped)),
	)
	if r1 == 0 {
		lock.Close()
		return nil, fmt.Errorf("worker state already in use: %w", callErr)
	}
	return func() {
		var unlockOverlapped syscall.Overlapped
		_, _, _ = procUnlockFile.Call(lock.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&unlockOverlapped)))
		_ = lock.Close()
	}, nil
}
