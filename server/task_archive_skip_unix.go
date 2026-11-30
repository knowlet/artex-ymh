//go:build unix

package server

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func fstatNoIntr(fd int, st *unix.Stat_t) error {
	for {
		err := unix.Fstat(fd, st)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err
	}
}

func unixStatKind(st *unix.Stat_t) uint32 {
	return uint32(st.Mode & unix.S_IFMT)
}

// addUnixSkip records name in the directory dirfd already has open. The walk
// rechecks that name on the same descriptor when the directory frame is
// popped, so a skipped name does not hold a descriptor of its own.
func addUnixSkip(dirfd int, name, path string, st *unix.Stat_t, skips *archiveSkipJournal) error {
	if skips == nil {
		return errors.New("nil task archive skip journal")
	}
	if !skipNameOK(name) {
		return &os.PathError{Op: "fstatat", Path: path, Err: errTaskArchiveSkipUnverified}
	}
	var parent unix.Stat_t
	if err := fstatNoIntr(dirfd, &parent); err != nil {
		return &os.PathError{Op: "fstat", Path: path, Err: err}
	}
	skips.add(archiveSkipRecord{
		ParentDev: uint64(parent.Dev),
		ParentIno: uint64(parent.Ino),
		Name:      name,
		Kind:      unixStatKind(st),
	})
	return nil
}

func rememberSkippedStat(dirfd int, name, path string, st *unix.Stat_t, skips *archiveSkipJournal) error {
	return addUnixSkip(dirfd, name, path, st, skips)
}

func rememberSkippedName(dirfd int, name, path string, skips *archiveSkipJournal) error {
	var st unix.Stat_t
	if err := fstatatNoFollow(dirfd, name, &st); err != nil {
		return &os.PathError{Op: "fstatat", Path: path, Err: errTaskArchiveSkipUnverified}
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		return &os.PathError{Op: "open", Path: path, Err: errTaskArchiveTypeChanged}
	case unix.S_IFDIR:
		return errTaskArchiveDirectory(path)
	default:
		return addUnixSkip(dirfd, name, path, &st, skips)
	}
}

// recheckSkipEntries checks the skipped children of the directory dirfd still
// has open. The descriptor is the one the walk listed, so a renamed parent or
// a path longer than PATH_MAX is still visible. A missing name is not treated
// as unchanged.
func recheckSkipEntries(dirfd int, skips *archiveSkipJournal) error {
	if skips == nil || len(skips.Entries) == 0 {
		return nil
	}
	var parent unix.Stat_t
	if err := fstatNoIntr(dirfd, &parent); err != nil {
		return &os.PathError{Op: "fstat", Path: ".", Err: errTaskArchiveSkipUnverified}
	}
	dev, ino := uint64(parent.Dev), uint64(parent.Ino)
	for _, index := range skips.parentIndexes(dev, ino) {
		if err := matchUnixSkip(dirfd, skips.Entries[index]); err != nil {
			return err
		}
	}
	return nil
}

func matchUnixSkip(dirfd int, rec archiveSkipRecord) error {
	if !skipNameOK(rec.Name) {
		return &os.PathError{Op: "fstatat", Path: rec.Name, Err: errTaskArchiveSkipUnverified}
	}
	var st unix.Stat_t
	if err := fstatatNoFollow(dirfd, rec.Name, &st); err != nil {
		return &os.PathError{Op: "fstatat", Path: rec.Name, Err: errTaskArchiveSkipUnverified}
	}
	if err := skipRecordMatches(rec, unixStatKind(&st), false, 0); err != nil {
		return &os.PathError{Op: "fstatat", Path: rec.Name, Err: err}
	}
	return nil
}

// verifyArchiveSkipJournal walks root by directory descriptor and checks each
// skipped child against the parent inode recorded for it. A path lookup of the
// saved name is not used: the parent may have been renamed inside the stage,
// and the joined path may not fit in PATH_MAX.
func verifyArchiveSkipJournal(root string, skips *archiveSkipJournal) error {
	if skips == nil || len(skips.Entries) == 0 {
		return nil
	}
	fd, err := openArchiveRoot(root)
	if err != nil {
		return &os.PathError{Op: "open", Path: root, Err: errTaskArchiveSkipUnverified}
	}
	defer unix.Close(fd)
	found := make([]bool, len(skips.Entries))
	index := indexArchiveSkips(skips.Entries)
	if err := verifyUnixSkipDir(fd, skips.Entries, index, found); err != nil {
		return err
	}
	for i, ok := range found {
		if !ok {
			return &os.PathError{Op: "open", Path: skips.Entries[i].Name, Err: errTaskArchiveSkipUnverified}
		}
	}
	return nil
}

func verifyUnixSkipDir(dirfd int, entries []archiveSkipRecord, index map[archiveParentKey][]int, found []bool) error {
	var parent unix.Stat_t
	if err := fstatNoIntr(dirfd, &parent); err != nil {
		return &os.PathError{Op: "fstat", Path: ".", Err: errTaskArchiveSkipUnverified}
	}
	dev, ino := uint64(parent.Dev), uint64(parent.Ino)
	for _, i := range index[archiveParentKey{dev: dev, ino: ino}] {
		if err := matchUnixSkip(dirfd, entries[i]); err != nil {
			return err
		}
		found[i] = true
	}
	listed, err := readDirFD(dirfd, ".")
	if err != nil {
		return err
	}
	for _, ent := range listed {
		if ent.Type()&os.ModeSymlink != 0 || !ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !skipNameOK(name) {
			continue
		}
		child, err := openatArchive(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC)
		if err != nil {
			if errors.Is(err, unix.ENOENT) || openFailedAsSymlink(dirfd, name, err) {
				continue
			}
			return &os.PathError{Op: "openat", Path: name, Err: errTaskArchiveSkipUnverified}
		}
		err = verifyUnixSkipDir(child, entries, index, found)
		_ = unix.Close(child)
		if err != nil {
			return err
		}
	}
	return nil
}
