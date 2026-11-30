package server

import (
	"io/fs"
	"os"
)

// archiveSkipPath is a name the walk left out of the archive. It is checked
// again before the archive is committed and before the staged tree is removed.
// A regular file or a real directory at that name was not archived, so removing
// the tree would delete it.
type archiveSkipPath struct {
	path    string
	typ     fs.FileMode
	missing bool
}

var archiveSkipPaths []archiveSkipPath

func resetArchiveSkipPaths() {
	archiveSkipPaths = nil
}

func rememberArchiveSkip(path string, mode fs.FileMode) {
	archiveSkipPaths = append(archiveSkipPaths, archiveSkipPath{path: path, typ: mode.Type()})
}

func rememberMissingArchiveSkip(path string) {
	archiveSkipPaths = append(archiveSkipPaths, archiveSkipPath{path: path, missing: true})
}

func recheckArchiveSkipPaths() error {
	for _, sk := range archiveSkipPaths {
		info, err := os.Lstat(sk.path)
		if err != nil {
			if os.IsNotExist(err) || archivePathRecheckSkipped(err) {
				continue
			}
			return err
		}
		if sk.missing {
			if info.Mode().IsRegular() {
				return &os.PathError{Op: "lstat", Path: sk.path, Err: errTaskArchiveTypeChanged}
			}
			if archiveSkipIsRealDir(info) {
				return errTaskArchiveDirectory(sk.path)
			}
			continue
		}
		if info.Mode().Type() == sk.typ {
			continue
		}
		if archiveSkipIsRealDir(info) {
			return errTaskArchiveDirectory(sk.path)
		}
		return &os.PathError{Op: "lstat", Path: sk.path, Err: errTaskArchiveTypeChanged}
	}
	return nil
}

// archiveSkipIsRealDir reports a directory the walk can descend into.
// A symlink is not one. A Windows junction is ModeIrregular and is skipped
// rather than descended into, so it is not one either.
func archiveSkipIsRealDir(info fs.FileInfo) bool {
	mode := info.Mode()
	return info.IsDir() && mode&os.ModeSymlink == 0 && mode&os.ModeIrregular == 0
}

// noteSkippedArchivePath records path after a skip decided from a path lookup.
// Unix records the type from fstatat on the directory descriptor instead.
func noteSkippedArchivePath(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			rememberMissingArchiveSkip(path)
			return nil
		}
		return err
	}
	mode := info.Mode()
	if mode.IsRegular() {
		return &os.PathError{Op: "lstat", Path: path, Err: errTaskArchiveTypeChanged}
	}
	if archiveSkipIsRealDir(info) {
		return errTaskArchiveDirectory(path)
	}
	rememberArchiveSkip(path, mode)
	return nil
}
