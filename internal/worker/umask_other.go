//go:build !unix

package worker

// RestrictUmask is a no-op on non-Unix platforms that do not support POSIX umask.
func RestrictUmask() {}
