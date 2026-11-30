//go:build !unix && !windows

package server

import (
	"io/fs"
	"os"
)

// openTaskArchiveRegular opens path and returns it only when Stat on that
// descriptor shows a regular file. A directory is an error, not a skip.
// Unix and Windows walk from a directory descriptor instead. This fallback
// follows a symlink swapped in after the listing.
func openTaskArchiveRegular(path string) (*os.File, fs.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	if info.IsDir() {
		file.Close()
		return nil, nil, errTaskArchiveDirectory(path)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		file.Close()
		return nil, nil, errTaskArchiveSkipSymlink
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, nil, errTaskArchiveSkipSpecial
	}
	return file, info, nil
}
