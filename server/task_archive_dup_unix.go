//go:build unix && !aix

package server

import (
	"errors"

	"golang.org/x/sys/unix"
)

// dupFD duplicates fd with FD_CLOEXEC set on the new descriptor.
// unix.Dup does not set that flag, so a subprocess started while ReadDir or
// Stat holds the duplicate would keep the descriptor after this process
// closes its copy.
func dupFD(fd int) (int, error) {
	for {
		dup, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return -1, err
		}
		return dup, nil
	}
}
