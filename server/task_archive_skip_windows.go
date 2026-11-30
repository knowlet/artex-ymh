//go:build windows

package server

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

type windowsFileID struct {
	vol  uint32
	idx  uint64
	attr uint32
}

type windowsChild struct {
	attr       uint32
	tag        uint32
	hasReparse bool
	isDir      bool
	kind       uint32
}

func windowsOpenDir(path string) (windows.Handle, error) {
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
		windows.FILE_LIST_DIRECTORY|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
}

func windowsOpenRelative(parent windows.Handle, name string, directory bool) (windows.Handle, error) {
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := &windows.OBJECT_ATTRIBUTES{
		RootDirectory: parent,
		ObjectName:    objectName,
	}
	oa.Length = uint32(unsafe.Sizeof(*oa))
	options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_OPEN_FOR_BACKUP_INTENT | windows.FILE_SYNCHRONOUS_IO_NONALERT)
	access := uint32(windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	if directory {
		options |= windows.FILE_DIRECTORY_FILE
		access |= windows.FILE_LIST_DIRECTORY
	} else {
		options |= windows.FILE_NON_DIRECTORY_FILE
	}
	var handle windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(
		&handle,
		access,
		oa,
		&iosb,
		nil,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN,
		options,
		0,
		0,
	)
	if err != nil {
		return 0, err
	}
	return handle, nil
}

func windowsHandleID(handle windows.Handle) (windowsFileID, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return windowsFileID{}, err
	}
	return windowsFileID{
		vol:  info.VolumeSerialNumber,
		idx:  uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
		attr: info.FileAttributes,
	}, nil
}

func windowsListChildren(handle windows.Handle) (map[string]windowsChild, error) {
	buf := make([]byte, 64*1024)
	out := map[string]windowsChild{}
	for {
		err := windows.GetFileInformationByHandleEx(handle, windows.FileIdBothDirectoryInfo, &buf[0], uint32(len(buf)))
		if err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				return out, nil
			}
			if errors.Is(err, windows.ERROR_MORE_DATA) && len(buf) < 1<<20 {
				buf = make([]byte, len(buf)*2)
				continue
			}
			return nil, err
		}
		offset := 0
		for {
			ent, ok := archiveBothDirEntryAt(buf, offset)
			if !ok {
				return nil, errTaskArchiveSkipUnverified
			}
			if ent.name != "." && ent.name != ".." && skipNameOK(ent.name) {
				child := windowsChild{attr: ent.attr}
				if ent.attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
					child.hasReparse = true
					child.tag = ent.ea
				}
				if ent.attr&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
					child.isDir = true
				}
				out[ent.name] = child
			}
			if ent.next == 0 {
				break
			}
			if ent.next < 0 || offset+ent.next <= offset {
				return nil, errTaskArchiveSkipUnverified
			}
			offset += ent.next
		}
	}
}

func windowsChildKind(parent windows.Handle, name string, child windowsChild) (windowsChild, error) {
	if child.hasReparse {
		switch child.tag {
		case archiveReparseTagSymlink, archiveReparseTagMountPoint, archiveReparseTagAFUnix:
			return child, nil
		default:
			return windowsChild{}, &os.PathError{Op: "open", Path: name, Err: errTaskArchiveReparsePoint}
		}
	}
	if child.isDir {
		return windowsChild{}, errTaskArchiveDirectory(name)
	}
	handle, err := windowsOpenRelative(parent, name, false)
	if err != nil {
		return windowsChild{}, &os.PathError{Op: "open", Path: name, Err: errTaskArchiveSkipUnverified}
	}
	defer windows.CloseHandle(handle)
	kind, err := windows.GetFileType(handle)
	if err != nil || kind == windows.FILE_TYPE_UNKNOWN {
		return windowsChild{}, &os.PathError{Op: "stat", Path: name, Err: errTaskArchiveSkipUnverified}
	}
	child.kind = kind
	return child, nil
}

func recordSkippedArchivePath(path string, skips *archiveSkipJournal) error {
	if skips == nil {
		return errors.New("nil task archive skip journal")
	}
	name := filepath.Base(path)
	if !skipNameOK(name) {
		return &os.PathError{Op: "open", Path: path, Err: errTaskArchiveSkipUnverified}
	}
	parent, err := windowsOpenDir(filepath.Dir(path))
	if err != nil {
		return &os.PathError{Op: "open", Path: path, Err: errTaskArchiveSkipUnverified}
	}
	defer windows.CloseHandle(parent)
	id, err := windowsHandleID(parent)
	if err != nil {
		return &os.PathError{Op: "stat", Path: path, Err: errTaskArchiveSkipUnverified}
	}
	if id.attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return &os.PathError{Op: "open", Path: path, Err: errTaskArchiveSkipUnverified}
	}
	children, err := windowsListChildren(parent)
	if err != nil {
		return &os.PathError{Op: "stat", Path: path, Err: errTaskArchiveSkipUnverified}
	}
	child, ok := children[name]
	if !ok {
		return &os.PathError{Op: "stat", Path: path, Err: errTaskArchiveSkipUnverified}
	}
	child, err = windowsChildKind(parent, name, child)
	if err != nil {
		return err
	}
	skips.Entries = append(skips.Entries, archiveSkipRecord{
		ParentDev:  uint64(id.vol),
		ParentIno:  id.idx,
		Name:       name,
		Kind:       child.kind,
		ReparseTag: child.tag,
		HasReparse: child.hasReparse,
	})
	return nil
}

func verifyArchiveSkipJournal(root string, skips *archiveSkipJournal) error {
	if skips == nil || len(skips.Entries) == 0 {
		return nil
	}
	handle, err := windowsOpenDir(root)
	if err != nil {
		return &os.PathError{Op: "open", Path: root, Err: errTaskArchiveSkipUnverified}
	}
	defer windows.CloseHandle(handle)
	found := make([]bool, len(skips.Entries))
	if err := windowsVerifyHandle(handle, skips.Entries, found); err != nil {
		return err
	}
	for i, ok := range found {
		if !ok {
			return &os.PathError{Op: "open", Path: skips.Entries[i].Name, Err: errTaskArchiveSkipUnverified}
		}
	}
	return nil
}

func windowsVerifyHandle(handle windows.Handle, entries []archiveSkipRecord, found []bool) error {
	id, err := windowsHandleID(handle)
	if err != nil {
		return &os.PathError{Op: "stat", Path: ".", Err: errTaskArchiveSkipUnverified}
	}
	if id.attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil
	}
	children, err := windowsListChildren(handle)
	if err != nil {
		return &os.PathError{Op: "stat", Path: ".", Err: errTaskArchiveSkipUnverified}
	}
	for i, rec := range entries {
		if rec.ParentDev != uint64(id.vol) || rec.ParentIno != id.idx {
			continue
		}
		child, ok := children[rec.Name]
		if !ok || !skipNameOK(rec.Name) {
			return &os.PathError{Op: "stat", Path: rec.Name, Err: errTaskArchiveSkipUnverified}
		}
		if !child.hasReparse && !child.isDir {
			observed, kindErr := windowsChildKind(handle, rec.Name, child)
			if kindErr != nil {
				return kindErr
			}
			child = observed
		}
		if err := skipRecordMatches(rec, child.kind, child.hasReparse, child.tag); err != nil {
			return &os.PathError{Op: "stat", Path: rec.Name, Err: err}
		}
		found[i] = true
	}
	for name, child := range children {
		if !child.isDir || child.hasReparse {
			continue
		}
		next, err := windowsOpenRelative(handle, name, true)
		if err != nil {
			return &os.PathError{Op: "open", Path: name, Err: errTaskArchiveSkipUnverified}
		}
		err = windowsVerifyHandle(next, entries, found)
		_ = windows.CloseHandle(next)
		if err != nil {
			return err
		}
	}
	return nil
}
