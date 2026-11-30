//go:build unix

package server

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func captureArchiveFileID(path string) (archiveFileID, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return archiveFileID{}, err
	}
	return archiveFileID{Dev: uint64(st.Dev), Ino: uint64(st.Ino)}, nil
}

func archivePathHasID(path string, id archiveFileID) (bool, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return false, err
	}
	return uint64(st.Dev) == id.Dev && uint64(st.Ino) == id.Ino, nil
}

// findArchiveFileID searches root without following symlinks. n is the number
// of matches. A search error means the identity could not be proved absent.
func findArchiveFileID(root string, id archiveFileID) (string, int, error) {
	fd, err := openArchiveRoot(root)
	if err != nil {
		return "", 0, err
	}
	defer unix.Close(fd)
	seen := map[archiveParentKey]struct{}{}
	var found string
	n, err := walkArchiveIdentity(fd, root, id, &found, seen)
	return found, n, err
}

func walkArchiveIdentity(dirfd int, dirPath string, id archiveFileID, found *string, seen map[archiveParentKey]struct{}) (int, error) {
	var st unix.Stat_t
	if err := fstatNoIntr(dirfd, &st); err != nil {
		return 0, err
	}
	self := archiveParentKey{dev: uint64(st.Dev), ino: uint64(st.Ino)}
	if _, ok := seen[self]; ok {
		return 0, nil
	}
	seen[self] = struct{}{}
	n := 0
	if self.dev == id.Dev && self.ino == id.Ino {
		*found = dirPath
		n = 1
	}
	entries, err := readDirFD(dirfd, dirPath)
	if err != nil {
		return n, err
	}
	for _, ent := range entries {
		name := ent.Name()
		if name == "" || name == "." || name == ".." {
			continue
		}
		var childStat unix.Stat_t
		if err := fstatatNoFollow(dirfd, name, &childStat); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return n, err
		}
		childPath := filepath.Join(dirPath, name)
		if childStat.Mode&unix.S_IFMT != unix.S_IFDIR {
			if uint64(childStat.Dev) == id.Dev && uint64(childStat.Ino) == id.Ino {
				n++
				*found = childPath
				if n > 1 {
					return n, nil
				}
			}
			continue
		}
		child, err := openatArchive(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC)
		if err != nil {
			if errors.Is(err, unix.ENOENT) || openFailedAsSymlink(dirfd, name, err) {
				continue
			}
			return n, err
		}
		childCount, childErr := walkArchiveIdentity(child, childPath, id, found, seen)
		_ = unix.Close(child)
		n += childCount
		if childErr != nil || n > 1 {
			return n, childErr
		}
	}
	return n, nil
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
