//go:build unix

package worker

import "syscall"

// RestrictUmask sets a private default file creation mask on Unix platforms.
func RestrictUmask() {
	syscall.Umask(0o077)
}
