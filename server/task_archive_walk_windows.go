//go:build windows

package server

import (
	"archive/tar"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"golang.org/x/sys/windows"
)

// archivePayloadFiles walks payloadDir from an open directory handle. Each
// child is classified from that handle's directory entry, or from a handle
// opened relative to it. A skipped name records the parent handle's identity
// and the type or reparse tag that authorized the skip. The parent is not
// opened again by path, and the other names in the directory are not listed
// again for that record.
func archivePayloadFiles(w *tar.Writer, payloadDir string, originalSize *int64, skips *archiveSkipJournal) error {
	if skips == nil {
		return errors.New("nil task archive skip journal")
	}
	handle, err := windowsOpenDir(payloadDir)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if err := archiveWindowsTree(w, handle, payloadDir, "", originalSize, skips); err != nil {
		return err
	}
	return verifyArchiveSkipJournal(payloadDir, skips)
}

func archiveWindowsTree(w *tar.Writer, handle windows.Handle, dirPath, rel string, originalSize *int64, skips *archiveSkipJournal) error {
	id, err := windowsHandleID(handle)
	if err != nil {
		return &os.PathError{Op: "stat", Path: dirPath, Err: errTaskArchiveSkipUnverified}
	}
	if id.attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return &os.PathError{Op: "open", Path: dirPath, Err: errTaskArchiveSkipUnverified}
	}
	children, err := windowsListChildren(handle)
	if err != nil {
		return &os.PathError{Op: "stat", Path: dirPath, Err: err}
	}
	names := make([]string, 0, len(children))
	for name := range children {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		child := children[name]
		path := filepath.Join(dirPath, name)
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		if child.hasReparse {
			if err := skipWindowsReparse(id, name, path, child, skips); err != nil {
				return err
			}
			continue
		}
		if child.isDir {
			if err := archiveWindowsDescend(w, handle, name, path, childRel, originalSize, skips); err != nil {
				return err
			}
			continue
		}
		if err := archiveWindowsFile(w, handle, id, name, path, childRel, originalSize, skips); err != nil {
			return err
		}
	}
	return recheckWindowsSkips(handle, skips)
}

func skipWindowsReparse(id windowsFileID, name, path string, child windowsChild, skips *archiveSkipJournal) error {
	action, err := classifyReparseTag(path, child.tag)
	if err != nil {
		return err
	}
	if err := recordWindowsSkip(id, name, child, skips); err != nil {
		return err
	}
	if action == archiveWalkSkipSymlink {
		logTaskArchiveSkipSymlink(path)
	} else {
		logTaskArchiveSkipSpecial(path)
	}
	return nil
}

func archiveWindowsDescend(w *tar.Writer, parent windows.Handle, name, path, rel string, originalSize *int64, skips *archiveSkipJournal) error {
	handle, err := windowsOpenRelative(parent, name, true)
	if err != nil {
		if windowsStatusIs(err, windows.STATUS_NOT_A_DIRECTORY) {
			id, idErr := windowsHandleID(parent)
			if idErr != nil {
				return &os.PathError{Op: "stat", Path: path, Err: errTaskArchiveSkipUnverified}
			}
			return archiveWindowsFile(w, parent, id, name, path, rel, originalSize, skips)
		}
		return &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer windows.CloseHandle(handle)
	info, err := statWindowsHandle(handle, path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errTaskArchiveDirectory(path)
	}
	if err := writeTaskArchiveHeader(w, info, rel); err != nil {
		return err
	}
	return archiveWindowsTree(w, handle, path, rel, originalSize, skips)
}

func archiveWindowsFile(w *tar.Writer, parent windows.Handle, parentID windowsFileID, name, path, rel string, originalSize *int64, skips *archiveSkipJournal) error {
	if taskArchiveBeforeOpen != nil {
		taskArchiveBeforeOpen(path)
	}
	handle, err := windowsOpenRelativeData(parent, name)
	if err != nil {
		if windowsStatusIs(err, windows.STATUS_FILE_IS_A_DIRECTORY) {
			return errTaskArchiveDirectory(path)
		}
		return &os.PathError{Op: "open", Path: path, Err: err}
	}
	file, info, decision, kind, err := classifyArchiveHandle(handle, path)
	if err != nil {
		return err
	}
	if decision.isReparse {
		child := windowsChild{hasReparse: true, tag: decision.tag}
		action, actionErr := classifyReparseTag(path, decision.tag)
		if actionErr != nil {
			return actionErr
		}
		if err := recordWindowsSkip(parentID, name, child, skips); err != nil {
			return err
		}
		if action == archiveWalkSkipSymlink {
			logTaskArchiveSkipSymlink(path)
		} else {
			logTaskArchiveSkipSpecial(path)
		}
		return nil
	}
	if decision.isDir {
		return errTaskArchiveDirectory(path)
	}
	if file == nil {
		// The open is not a reparse point and not a file Go can copy. Record
		// the file type read from this handle. A regular file is FILE_TYPE_DISK
		// and is archived above; it is not stored as a skip.
		if kind == 0 || kind == windows.FILE_TYPE_DISK || kind == windows.FILE_TYPE_UNKNOWN {
			return &os.PathError{Op: "open", Path: path, Err: errTaskArchiveSkipUnverified}
		}
		child := windowsChild{kind: kind}
		if err := recordWindowsSkip(parentID, name, child, skips); err != nil {
			return err
		}
		logTaskArchiveSkipSpecial(path)
		return nil
	}
	return storeOpenedTaskArchiveFile(w, file, info, rel, originalSize)
}

// classifyArchiveHandle takes ownership of handle. A reparse point returns
// its tag and no file. A directory returns isDir. A disk file returns the
// file. Any other type returns the GetFileType value and no file.
func classifyArchiveHandle(handle windows.Handle, path string) (*os.File, fs.FileInfo, archiveFreshStat, uint32, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		_ = windows.CloseHandle(handle)
		return nil, nil, archiveFreshStat{}, 0, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	st := archiveFreshStat{fresh: true}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		tag, tagErr := windowsReparseTag(handle)
		_ = windows.CloseHandle(handle)
		if tagErr != nil {
			return nil, nil, st, 0, &os.PathError{Op: "open", Path: path, Err: tagErr}
		}
		st.isReparse = true
		st.tag = tag
		return nil, nil, st, 0, nil
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		_ = windows.CloseHandle(handle)
		st.isDir = true
		return nil, nil, st, 0, nil
	}
	kind, kindErr := windows.GetFileType(handle)
	if kindErr != nil || kind == windows.FILE_TYPE_UNKNOWN {
		_ = windows.CloseHandle(handle)
		if kindErr == nil {
			kindErr = errTaskArchiveSkipUnverified
		}
		return nil, nil, st, 0, &os.PathError{Op: "stat", Path: path, Err: kindErr}
	}
	if kind != windows.FILE_TYPE_DISK {
		_ = windows.CloseHandle(handle)
		return nil, nil, st, kind, nil
	}
	file := os.NewFile(uintptr(handle), path)
	if file == nil {
		_ = windows.CloseHandle(handle)
		return nil, nil, st, 0, &os.PathError{Op: "open", Path: path, Err: windows.ERROR_INVALID_HANDLE}
	}
	stat, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, st, 0, err
	}
	if stat.IsDir() {
		_ = file.Close()
		st.isDir = true
		return nil, nil, st, 0, nil
	}
	if !stat.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, st, 0, &os.PathError{Op: "open", Path: path, Err: errTaskArchiveSkipUnverified}
	}
	return file, stat, st, kind, nil
}

func statWindowsHandle(handle windows.Handle, name string) (fs.FileInfo, error) {
	proc := windows.CurrentProcess()
	var dup windows.Handle
	if err := windows.DuplicateHandle(proc, handle, proc, &dup, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return nil, &os.PathError{Op: "stat", Path: name, Err: err}
	}
	file := os.NewFile(uintptr(dup), name)
	if file == nil {
		_ = windows.CloseHandle(dup)
		return nil, &os.PathError{Op: "stat", Path: name, Err: windows.ERROR_INVALID_HANDLE}
	}
	info, err := file.Stat()
	closeErr := file.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return info, nil
}
