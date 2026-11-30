//go:build aix

package server

import (
	"errors"

	"golang.org/x/sys/unix"
)

// dupFD duplicates fd and sets FD_CLOEXEC. AIX has no F_DUPFD_CLOEXEC, so the
// flag is set on the new descriptor before it is returned. A fork in that
// window can still inherit it; the platforms this tree builds use the
// cloexec fcntl instead.
func dupFD(fd int) (int, error) {
	for {
		dup, err := unix.Dup(fd)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return -1, err
		}
		if _, err := unix.FcntlInt(uintptr(dup), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			_ = unix.Close(dup)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return -1, err
		}
		return dup, nil
	}
}
