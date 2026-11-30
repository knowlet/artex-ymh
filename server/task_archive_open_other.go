//go:build !unix

package server

import (
	"io/fs"
	"os"
)

// openTaskArchiveRegular opens path and returns it only when Stat on that
// descriptor shows a regular file. Unix uses a non-blocking, no-follow open;
// other platforms have no FIFO race of that form.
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
