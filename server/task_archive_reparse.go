package server

import (
	"io/fs"
	"os"
)

const (
	archiveReparseTagMountPoint uint32 = 0xA0000003
	archiveReparseTagSymlink    uint32 = 0xA000000C
	// archiveReparseTagCloud is IO_REPARSE_TAG_CLOUD. Go reports that tag as
	// ModeIrregular, so a skip of non-regular files would drop the placeholder.
	archiveReparseTagCloud uint32 = 0x9000001A
)

type archiveWalkAction int

const (
	archiveWalkFile archiveWalkAction = iota
	archiveWalkDir
	archiveWalkSkipSymlink
	archiveWalkSkipSpecial
)

// taskArchiveReparseLookup, when set, supplies the reparse tag for path.
// ok is false when path is not a reparse point. Tests set this because a
// cloud placeholder cannot be created in this environment. Production leaves
// it nil and uses the platform lookup.
var taskArchiveReparseLookup func(path string) (tag uint32, ok bool, err error)

func lookupArchiveReparse(path string) (uint32, bool, error) {
	if taskArchiveReparseLookup != nil {
		return taskArchiveReparseLookup(path)
	}
	return platformArchiveReparse(path)
}

// archiveReparseError returns errTaskArchiveSkipSymlink for a symlink or
// junction, errTaskArchiveReparsePoint for any other reparse tag, and nil
// when path is not a reparse point. A lookup failure fails the archive.
func archiveReparseError(path string) error {
	tag, ok, err := lookupArchiveReparse(path)
	if err != nil {
		return &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if !ok {
		return nil
	}
	switch tag {
	case archiveReparseTagSymlink, archiveReparseTagMountPoint:
		return errTaskArchiveSkipSymlink
	default:
		return &os.PathError{Op: "open", Path: path, Err: errTaskArchiveReparsePoint}
	}
}

// nonUnixArchiveAction decides a WalkDir entry. Reparse tags are resolved
// before a directory is descended and before a non-regular file is skipped.
// Go reports a cloud placeholder as ModeIrregular, which would otherwise be
// left out and then deleted when staging commits.
func nonUnixArchiveAction(path string, isDir bool, mode fs.FileMode) (archiveWalkAction, error) {
	if isDir || mode&os.ModeSymlink != 0 || !mode.IsRegular() {
		if err := archiveReparseError(path); err != nil {
			return 0, err
		}
	}
	switch {
	case mode&os.ModeSymlink != 0:
		return archiveWalkSkipSymlink, nil
	case isDir:
		return archiveWalkDir, nil
	case !mode.IsRegular():
		return archiveWalkSkipSpecial, nil
	default:
		return archiveWalkFile, nil
	}
}
