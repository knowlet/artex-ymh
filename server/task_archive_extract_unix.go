//go:build unix

package server

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// extractArchiveEntry creates one archive entry through directory descriptors.
// openat and mkdirat only see one component, so a relative path longer than
// PATH_MAX still restores when each component fits in the directory. Passing
// the joined path to MkdirAll or OpenFile returns ENAMETOOLONG after staging
// has already deleted the originals.
func extractArchiveEntry(destination, clean string, header *tar.Header, r io.Reader) error {
	switch header.Typeflag {
	case tar.TypeDir, tar.TypeReg, tar.TypeRegA:
	default:
		return fmt.Errorf("unsupported task archive entry type %d", header.Typeflag)
	}
	parts := splitArchiveRelative(clean)
	if len(parts) == 0 {
		return fmt.Errorf("unsafe task archive path %q", clean)
	}
	root, err := openArchiveRoot(destination)
	if err != nil {
		return err
	}
	defer unix.Close(root)
	return extractAt(root, parts, header, r)
}

func splitArchiveRelative(clean string) []string {
	raw := strings.Split(clean, string(os.PathSeparator))
	parts := make([]string, 0, len(raw))
	for _, part := range raw {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

func extractAt(rootfd int, parts []string, header *tar.Header, r io.Reader) error {
	dirfd := rootfd
	child := -1
	defer func() {
		if child >= 0 {
			_ = unix.Close(child)
		}
	}()
	for i, part := range parts {
		if part == "." || part == ".." || strings.Contains(part, "/") {
			return fmt.Errorf("unsafe task archive path %q", part)
		}
		last := i == len(parts)-1
		if !last || header.Typeflag == tar.TypeDir {
			if err := mkdiratArchive(dirfd, part, archiveDirMode); err != nil && !errors.Is(err, unix.EEXIST) {
				return &os.PathError{Op: "mkdirat", Path: part, Err: err}
			}
			next, err := openatArchive(dirfd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC)
			if err != nil {
				return &os.PathError{Op: "openat", Path: part, Err: err}
			}
			if child >= 0 {
				_ = unix.Close(child)
			}
			child = next
			dirfd = next
			continue
		}
		return writeExtractFile(dirfd, part, header, r)
	}
	return nil
}

func mkdiratArchive(dirfd int, name string, mode fs.FileMode) error {
	for {
		err := unix.Mkdirat(dirfd, name, uint32(mode))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err
	}
}

func writeExtractFile(dirfd int, name string, header *tar.Header, r io.Reader) error {
	var fd int
	var err error
	for {
		fd, err = unix.Openat(dirfd, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, uint32(header.Mode)&0o777)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		break
	}
	if err != nil {
		return &os.PathError{Op: "openat", Path: name, Err: err}
	}
	file := os.NewFile(uintptr(fd), name)
	if file == nil {
		_ = unix.Close(fd)
		return &os.PathError{Op: "open", Path: name, Err: unix.EBADF}
	}
	_, copyErr := io.CopyN(file, r, header.Size)
	closeErr := file.Close()
	return errors.Join(copyErr, closeErr)
}

func openArchiveRoot(path string) (int, error) {
	for {
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return -1, &os.PathError{Op: "open", Path: path, Err: err}
		}
		return fd, nil
	}
}

func openatArchive(dirfd int, name string, flags int) (int, error) {
	for {
		fd, err := unix.Openat(dirfd, name, flags, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return fd, err
	}
}

func syncArchiveDir(dir string) error {
	fd, err := openArchiveRoot(dir)
	if err != nil {
		return err
	}
	syncErr := unix.Fsync(fd)
	closeErr := unix.Close(fd)
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
