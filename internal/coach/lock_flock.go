//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package coach

import (
	"errors"
	"os"
	"syscall"
)

// tryLock says whether f is locked now, and is no error when another command
// has it.
func tryLock(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
		return false, nil
	}
	return err == nil, err
}

// gone says whether no process has this ID.
func gone(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }
