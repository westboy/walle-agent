//go:build !windows

package storage

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func prepareExecutionLockFile(file *os.File) error {
	unix.CloseOnExec(int(file.Fd()))
	return nil
}

func acquireExecutionLock(file *os.File) error {
	err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return ErrDataDirBusy
	}
	return err
}

func releaseExecutionLock(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_UN)
}
