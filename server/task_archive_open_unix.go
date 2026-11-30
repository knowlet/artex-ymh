//go:build unix

package server

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// openTaskArchiveRegular opens path with O_RDONLY|O_NONBLOCK|O_NOFOLLOW and
// returns that descriptor only when Fstat shows a regular file. O_NONBLOCK
// keeps a FIFO swapped in after the directory listing from blocking open.
// O_NOFOLLOW refuses a symlink swapped in at the same point. The FileInfo is
// from Fstat of this descriptor, and the caller copies this same file.
func openTaskArchiveRegular(path string) (*os.File, fs.FileInfo, error) {
	fd, err := openTaskArchiveNoFollow(path)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, nil, errTaskArchiveSkipSymlink
		}
		// A unix socket path fails open with ENXIO. Some systems also return
		// ENXIO for a FIFO that has no writer. There is no descriptor to copy.
		if errors.Is(err, unix.ENXIO) {
			return nil, nil, errTaskArchiveSkipSpecial
		}
		return nil, nil, err
	}
	regular, err := archiveFDIsRegular(fd)
	if err != nil {
		unix.Close(fd)
		return nil, nil, &os.PathError{Op: "fstat", Path: path, Err: err}
	}
	if !regular {
		unix.Close(fd)
		return nil, nil, errTaskArchiveSkipSpecial
	}
	// Regular-file reads must not observe O_NONBLOCK. The flag is only there
	// so open of a raced-in FIFO returns.
	if err := unix.SetNonblock(fd, false); err != nil {
		unix.Close(fd)
		return nil, nil, &os.PathError{Op: "setnonblock", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	if file == nil {
		unix.Close(fd)
		return nil, nil, &os.PathError{Op: "open", Path: path, Err: unix.EBADF}
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, nil, errTaskArchiveSkipSpecial
	}
	return file, info, nil
}

func openTaskArchiveNoFollow(path string) (int, error) {
	for {
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return -1, &os.PathError{Op: "open", Path: path, Err: err}
		}
		return fd, nil
	}
}

func archiveFDIsRegular(fd int) (bool, error) {
	var st unix.Stat_t
	for {
		err := unix.Fstat(fd, &st)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false, err
		}
		return st.Mode&unix.S_IFMT == unix.S_IFREG, nil
	}
}
