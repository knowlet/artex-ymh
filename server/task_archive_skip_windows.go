//go:build windows

package server

import (
	"errors"
	"os"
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
	fileID     uint64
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
	options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_OPEN_FOR_BACKUP_INTENT | windows.FILE_SYNCHRONOUS_IO_NONALERT)
	access := uint32(windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	if directory {
		options |= windows.FILE_DIRECTORY_FILE
		access |= windows.FILE_LIST_DIRECTORY
	} else {
		options |= windows.FILE_NON_DIRECTORY_FILE
	}
	return windowsOpenRelativeAccess(parent, name, access, options)
}

// windowsOpenRelativeData opens one child for reading. FILE_OPEN_REPARSE_POINT
// keeps a symlink or junction from being followed. The parent handle is the
// directory the walk already has open.
func windowsOpenRelativeData(parent windows.Handle, name string) (windows.Handle, error) {
	options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_OPEN_FOR_BACKUP_INTENT | windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_NON_DIRECTORY_FILE)
	access := uint32(windows.FILE_READ_DATA | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	return windowsOpenRelativeAccess(parent, name, access, options)
}

// windowsOpenChild opens one named child of parent without asking for a
// directory or a file. Verification uses it so a replacement is visible as
// whatever it is now, and so the directory's other names are not enumerated.
func windowsOpenChild(parent windows.Handle, name string) (windows.Handle, error) {
	options := uint32(windows.FILE_OPEN_REPARSE_POINT | windows.FILE_OPEN_FOR_BACKUP_INTENT | windows.FILE_SYNCHRONOUS_IO_NONALERT)
	access := uint32(windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	return windowsOpenRelativeAccess(parent, name, access, options)
}

func windowsOpenRelativeAccess(parent windows.Handle, name string, access, options uint32) (windows.Handle, error) {
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := &windows.OBJECT_ATTRIBUTES{
		RootDirectory: parent,
		ObjectName:    objectName,
	}
	oa.Length = uint32(unsafe.Sizeof(*oa))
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

func windowsStatusIs(err error, status windows.NTStatus) bool {
	var got windows.NTStatus
	if !errors.As(err, &got) {
		return false
	}
	return got == status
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
				child := windowsChild{attr: ent.attr, fileID: ent.fileID}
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

// recordWindowsSkip stores the skip decision already made for name in the
// directory handle id was read from. child is that decision: its reparse tag
// or file type, not a later lookup of the path.
func recordWindowsSkip(id windowsFileID, name string, child windowsChild, skips *archiveSkipJournal) error {
	if skips == nil {
		return errors.New("nil task archive skip journal")
	}
	if !skipNameOK(name) {
		return &os.PathError{Op: "open", Path: name, Err: errTaskArchiveSkipUnverified}
	}
	if id.attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return &os.PathError{Op: "open", Path: name, Err: errTaskArchiveSkipUnverified}
	}
	skips.add(archiveSkipRecord{
		ParentDev:  uint64(id.vol),
		ParentIno:  id.idx,
		Name:       name,
		Kind:       child.kind,
		ReparseTag: child.tag,
		HasReparse: child.hasReparse,
	})
	return nil
}

// windowsStatChild reads one child relative to parent. It does not list the
// directory. A reparse point keeps the tag from this open; a later regular
// file is not reported as the type that authorized a skip.
func windowsStatChild(parent windows.Handle, name string) (windowsChild, error) {
	handle, err := windowsOpenChild(parent, name)
	if err != nil {
		return windowsChild{}, err
	}
	defer windows.CloseHandle(handle)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return windowsChild{}, err
	}
	child := windowsChild{attr: info.FileAttributes}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		tag, tagErr := windowsReparseTag(handle)
		if tagErr != nil {
			return windowsChild{}, tagErr
		}
		child.hasReparse = true
		child.tag = tag
		return child, nil
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		child.isDir = true
		return child, nil
	}
	kind, err := windows.GetFileType(handle)
	if err != nil || kind == windows.FILE_TYPE_UNKNOWN {
		return windowsChild{}, errTaskArchiveSkipUnverified
	}
	child.kind = kind
	return child, nil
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
	index := indexArchiveSkips(skips.Entries)
	if err := windowsVerifyHandle(handle, skips.Entries, index, found); err != nil {
		return err
	}
	for i, ok := range found {
		if !ok {
			return &os.PathError{Op: "open", Path: skips.Entries[i].Name, Err: errTaskArchiveSkipUnverified}
		}
	}
	return nil
}

func windowsVerifyHandle(handle windows.Handle, entries []archiveSkipRecord, index map[archiveParentKey][]int, found []bool) error {
	id, err := windowsHandleID(handle)
	if err != nil {
		return &os.PathError{Op: "stat", Path: ".", Err: errTaskArchiveSkipUnverified}
	}
	if id.attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil
	}
	for _, i := range index[archiveParentKey{dev: uint64(id.vol), ino: id.idx}] {
		rec := entries[i]
		if err := matchWindowsSkip(handle, rec); err != nil {
			return err
		}
		found[i] = true
	}
	children, err := windowsListChildren(handle)
	if err != nil {
		return &os.PathError{Op: "stat", Path: ".", Err: errTaskArchiveSkipUnverified}
	}
	for name, child := range children {
		if !child.isDir || child.hasReparse {
			continue
		}
		next, err := windowsOpenRelative(handle, name, true)
		if err != nil {
			return &os.PathError{Op: "open", Path: name, Err: errTaskArchiveSkipUnverified}
		}
		err = windowsVerifyHandle(next, entries, index, found)
		_ = windows.CloseHandle(next)
		if err != nil {
			return err
		}
	}
	return nil
}

func matchWindowsSkip(parent windows.Handle, rec archiveSkipRecord) error {
	if !skipNameOK(rec.Name) {
		return &os.PathError{Op: "stat", Path: rec.Name, Err: errTaskArchiveSkipUnverified}
	}
	child, err := windowsStatChild(parent, rec.Name)
	if err != nil {
		return &os.PathError{Op: "stat", Path: rec.Name, Err: errTaskArchiveSkipUnverified}
	}
	if err := skipRecordMatches(rec, child.kind, child.hasReparse, child.tag); err != nil {
		return &os.PathError{Op: "stat", Path: rec.Name, Err: err}
	}
	return nil
}

func recheckWindowsSkips(parent windows.Handle, skips *archiveSkipJournal) error {
	if skips == nil || len(skips.Entries) == 0 {
		return nil
	}
	id, err := windowsHandleID(parent)
	if err != nil {
		return &os.PathError{Op: "stat", Path: ".", Err: errTaskArchiveSkipUnverified}
	}
	for _, index := range skips.parentIndexes(uint64(id.vol), id.idx) {
		if err := matchWindowsSkip(parent, skips.Entries[index]); err != nil {
			return err
		}
	}
	return nil
}
