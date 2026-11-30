//go:build windows

package server

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

// errTaskArchiveReparsePoint is returned for a reparse point that is neither a
// symlink nor a junction. The handle was opened with FILE_FLAG_OPEN_REPARSE_POINT,
// so reading it would store the reparse data rather than the file bytes.
var errTaskArchiveReparsePoint = errors.New("task archive reparse point")

// openTaskArchiveRegular opens path without following a symlink or junction,
// and returns that handle only when it is a regular file. A directory fails
// the archive. The caller copies this handle.
func openTaskArchiveRegular(path string) (*os.File, fs.FileInfo, error) {
	pathp, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, nil, err
	}
	// BACKUP_SEMANTICS lets the call open a directory so a file replaced by a
	// directory is visible as a directory. OPEN_REPARSE_POINT keeps the call
	// from following a symlink or junction swapped in after the listing.
	handle, err := windows.CreateFile(
		pathp,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return nil, nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, nil, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		tag, tagErr := windowsReparseTag(handle)
		_ = windows.CloseHandle(handle)
		if tagErr != nil {
			return nil, nil, &os.PathError{Op: "open", Path: path, Err: tagErr}
		}
		switch tag {
		case windows.IO_REPARSE_TAG_SYMLINK, windows.IO_REPARSE_TAG_MOUNT_POINT:
			return nil, nil, errTaskArchiveSkipSymlink
		default:
			return nil, nil, &os.PathError{Op: "open", Path: path, Err: errTaskArchiveReparsePoint}
		}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(handle)
		return nil, nil, errTaskArchiveDirectory(path)
	}
	file := os.NewFile(uintptr(handle), path)
	if file == nil {
		_ = windows.CloseHandle(handle)
		return nil, nil, &os.PathError{Op: "open", Path: path, Err: windows.ERROR_INVALID_HANDLE}
	}
	stat, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if stat.IsDir() {
		_ = file.Close()
		return nil, nil, errTaskArchiveDirectory(path)
	}
	if stat.Mode()&os.ModeSymlink != 0 {
		_ = file.Close()
		return nil, nil, errTaskArchiveSkipSymlink
	}
	if !stat.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, errTaskArchiveSkipSpecial
	}
	return file, stat, nil
}

func windowsReparseTag(handle windows.Handle) (uint32, error) {
	buf := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var n uint32
	err := windows.DeviceIoControl(handle, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buf[0], uint32(len(buf)), &n, nil)
	if err != nil {
		return 0, err
	}
	if n < 4 {
		return 0, errors.New("task archive reparse point is truncated")
	}
	return binary.LittleEndian.Uint32(buf[:4]), nil
}
