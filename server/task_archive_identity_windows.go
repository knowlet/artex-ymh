//go:build windows

package server

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

func captureArchiveFileID(path string) (archiveFileID, error) {
	handle, err := windowsOpenID(path)
	if err != nil {
		return archiveFileID{}, err
	}
	defer windows.CloseHandle(handle)
	id, err := windowsHandleID(handle)
	if err != nil {
		return archiveFileID{}, err
	}
	return archiveFileID{Dev: uint64(id.vol), Ino: id.idx}, nil
}

func archivePathHasID(path string, id archiveFileID) (bool, error) {
	got, err := captureArchiveFileID(path)
	if err != nil {
		return false, err
	}
	return got == id, nil
}

func findArchiveFileID(root string, id archiveFileID) (string, int, error) {
	handle, err := windowsOpenDir(root)
	if err != nil {
		return "", 0, err
	}
	defer windows.CloseHandle(handle)
	seen := map[archiveParentKey]struct{}{}
	var found string
	n, err := walkWindowsIdentity(handle, root, id, &found, seen)
	return found, n, err
}

func walkWindowsIdentity(handle windows.Handle, dirPath string, id archiveFileID, found *string, seen map[archiveParentKey]struct{}) (int, error) {
	self, err := windowsHandleID(handle)
	if err != nil {
		return 0, err
	}
	if self.attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return 0, nil
	}
	key := archiveParentKey{dev: uint64(self.vol), ino: self.idx}
	if _, ok := seen[key]; ok {
		return 0, nil
	}
	seen[key] = struct{}{}
	n := 0
	if key.dev == id.Dev && key.ino == id.Ino {
		*found = dirPath
		n = 1
	}
	children, err := windowsListChildren(handle)
	if err != nil {
		return n, err
	}
	for name, child := range children {
		childPath := filepath.Join(dirPath, name)
		if child.isDir && !child.hasReparse {
			next, err := windowsOpenRelative(handle, name, true)
			if err != nil {
				return n, err
			}
			childCount, childErr := walkWindowsIdentity(next, childPath, id, found, seen)
			_ = windows.CloseHandle(next)
			n += childCount
			if childErr != nil || n > 1 {
				return n, childErr
			}
			continue
		}
		if uint64(self.vol) == id.Dev && child.fileID == id.Ino {
			n++
			*found = childPath
			if n > 1 {
				return n, nil
			}
		}
	}
	return n, nil
}

func windowsOpenID(path string) (windows.Handle, error) {
	opened, err := archiveWindowsPath(path)
	if err != nil {
		return 0, err
	}
	pathp, err := windows.UTF16PtrFromString(opened)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(
		pathp,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
}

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
