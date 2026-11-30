//go:build windows

package server

import "golang.org/x/sys/windows"

// syncArchiveDir flushes the directory that holds a published journal.
// os.Open of a directory returns ERROR_INVALID_FUNCTION from Sync on Windows.
func syncArchiveDir(dir string) error {
	pathp, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(
		pathp,
		windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return err
	}
	syncErr := windows.FlushFileBuffers(handle)
	closeErr := windows.CloseHandle(handle)
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
