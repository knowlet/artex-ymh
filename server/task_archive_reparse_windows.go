//go:build windows

package server

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// platformArchiveReparse reads the reparse tag from the directory entry
// without opening the file for data. FindFirstFile reports the tag in
// Reserved0 when FILE_ATTRIBUTE_REPARSE_POINT is set, including for a cloud
// placeholder Go has already labeled ModeIrregular.
func platformArchiveReparse(path string) (archiveFreshStat, error) {
	opened, err := archiveWindowsPath(path)
	if err != nil {
		return archiveFreshStat{}, err
	}
	pathp, err := windows.UTF16PtrFromString(opened)
	if err != nil {
		return archiveFreshStat{}, err
	}
	var data windows.Win32finddata
	handle, err := windows.FindFirstFile(pathp, &data)
	if err != nil {
		return archiveFreshStat{}, &os.PathError{Op: "FindFirstFile", Path: path, Err: err}
	}
	_ = windows.FindClose(handle)
	st := archiveFreshStat{
		fresh: true,
		isDir: data.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
	}
	if data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		st.isReparse = true
		st.tag = data.Reserved0
	}
	return st, nil
}

// archiveWindowsPath is the path passed to CreateFileW and FindFirstFile.
// A long path is made absolute and given an extended-length prefix. Go's
// os.Open does that itself; a raw CreateFileW does not.
func archiveWindowsPath(path string) (string, error) {
	if windowsPathIsPrefixed(path) {
		return path, nil
	}
	abs := path
	if !windowsPathIsAbsolute(strings.ReplaceAll(path, "/", `\`)) {
		var err error
		abs, err = filepath.Abs(path)
		if err != nil {
			return "", err
		}
	}
	return extendedLengthPath(abs), nil
}
