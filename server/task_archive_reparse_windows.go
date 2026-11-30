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
func platformArchiveReparse(path string) (uint32, bool, error) {
	opened, err := archiveWindowsPath(path)
	if err != nil {
		return 0, false, err
	}
	pathp, err := windows.UTF16PtrFromString(opened)
	if err != nil {
		return 0, false, err
	}
	var data windows.Win32finddata
	handle, err := windows.FindFirstFile(pathp, &data)
	if err != nil {
		return 0, false, &os.PathError{Op: "FindFirstFile", Path: path, Err: err}
	}
	_ = windows.FindClose(handle)
	if data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return 0, false, nil
	}
	return data.Reserved0, true, nil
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
