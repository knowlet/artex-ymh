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
	// archiveReparseTagAFUnix is IO_REPARSE_TAG_AF_UNIX. Go reports that tag
	// as ModeSocket. x/sys does not export the constant. A filesystem socket
	// is skipped, the same as a Unix socket; any other reparse tag still fails.
	archiveReparseTagAFUnix uint32 = 0x80000023
)

type archiveWalkAction int

const (
	archiveWalkFile archiveWalkAction = iota
	archiveWalkDir
	archiveWalkSkipSymlink
	archiveWalkSkipSpecial
)

// archiveFreshStat is the current directory entry, not the mode WalkDir cached.
// fresh is false when this platform cannot stat the entry. Windows and tests
// set it. A cleared reparse attribute must be classified from this stat:
// the cached mode still describes the symlink or placeholder that used to
// be there.
type archiveFreshStat struct {
	fresh     bool
	isDir     bool
	isReparse bool
	tag       uint32
}

// taskArchiveReparseLookup, when set, supplies the current attributes of path.
// Tests set this because a cloud placeholder cannot be created in this
// environment. Production leaves it nil and uses the platform lookup.
var taskArchiveReparseLookup func(path string) (archiveFreshStat, error)

func lookupArchiveFresh(path string) (archiveFreshStat, error) {
	if taskArchiveReparseLookup != nil {
		return taskArchiveReparseLookup(path)
	}
	return platformArchiveReparse(path)
}

// classifyReparseTag is the skip decision for one reparse tag. A symlink or
// junction is left out, an AF_UNIX tag is a filesystem socket and is left
// out, and any other tag fails the archive. The caller records this tag,
// not a later lookup.
func classifyReparseTag(path string, tag uint32) (archiveWalkAction, error) {
	switch tag {
	case archiveReparseTagSymlink, archiveReparseTagMountPoint:
		return archiveWalkSkipSymlink, nil
	case archiveReparseTagAFUnix:
		return archiveWalkSkipSpecial, nil
	default:
		return 0, &os.PathError{Op: "open", Path: path, Err: errTaskArchiveReparsePoint}
	}
}

// archiveReparseError returns errTaskArchiveSkipSymlink for a symlink or
// junction, errTaskArchiveSkipSpecial for an AF_UNIX socket, and
// errTaskArchiveReparsePoint for any other reparse tag. It returns nil when
// path is not a reparse point. A lookup failure fails the archive.
func archiveReparseError(path string) error {
	st, err := lookupArchiveFresh(path)
	if err != nil {
		return &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if !st.isReparse {
		return nil
	}
	action, err := classifyReparseTag(path, st.tag)
	if err != nil {
		return err
	}
	if action == archiveWalkSkipSymlink {
		return errTaskArchiveSkipSymlink
	}
	return errTaskArchiveSkipSpecial
}

// nonUnixArchiveAction decides a WalkDir entry from the current attributes.
// The listing mode is only a fallback where the platform cannot stat.
// A symlink or cloud placeholder that is now a regular file is archived.
// A name that is now a directory, but was not listed as one, cannot be
// descended into: WalkDir keeps the cached directory bit and would omit the
// new tree, so that case fails the archive.
func nonUnixArchiveAction(path string, isDir bool, mode fs.FileMode) (archiveWalkAction, error) {
	st, err := lookupArchiveFresh(path)
	if err != nil {
		return 0, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if !st.fresh {
		return cachedArchiveAction(isDir, mode), nil
	}
	if st.isReparse {
		action, err := classifyReparseTag(path, st.tag)
		if err != nil {
			return 0, err
		}
		if action == archiveWalkSkipSymlink {
			return 0, errTaskArchiveSkipSymlink
		}
		return action, nil
	}
	if st.isDir {
		if !isDir {
			return 0, errTaskArchiveDirectory(path)
		}
		return archiveWalkDir, nil
	}
	// The reparse attribute is clear and this is not a directory. A listing
	// mode that came from a reparse point, or a listed directory, is stale.
	if isDir || mode&os.ModeSymlink != 0 || mode&os.ModeIrregular != 0 || mode&os.ModeSocket != 0 {
		return archiveWalkFile, nil
	}
	if mode.IsRegular() {
		return archiveWalkFile, nil
	}
	return archiveWalkSkipSpecial, nil
}

func cachedArchiveAction(isDir bool, mode fs.FileMode) archiveWalkAction {
	switch {
	case mode&os.ModeSymlink != 0:
		return archiveWalkSkipSymlink
	case isDir:
		return archiveWalkDir
	case !mode.IsRegular():
		return archiveWalkSkipSpecial
	default:
		return archiveWalkFile
	}
}
