//go:build unix

package server

import (
	"archive/tar"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

type archiveEntryKind int

const (
	archiveKindRegular archiveEntryKind = iota
	archiveKindDirectory
	archiveKindSymlink
	archiveKindSpecial
)

type archiveDirFrame struct {
	fd      int
	path    string
	rel     string
	entries []fs.DirEntry
	index   int
}

// archivePayloadFiles walks payloadDir from an open directory descriptor.
// Each child is opened with openat and O_NOFOLLOW relative to the directory
// that was listed. O_NOFOLLOW on a path open covers only the final component,
// so a parent replaced by a symlink would otherwise redirect the copy.
func archivePayloadFiles(w *tar.Writer, payloadDir string, originalSize *int64, skips *archiveSkipJournal) error {
	if skips == nil {
		return errors.New("nil task archive skip journal")
	}
	fd, err := openArchiveRoot(payloadDir)
	if err != nil {
		return err
	}
	entries, err := readDirFD(fd, payloadDir)
	if err != nil {
		_ = unix.Close(fd)
		return err
	}
	frames := []archiveDirFrame{{fd: fd, path: payloadDir, entries: entries}}
	defer func() { closeArchiveFrames(frames) }()
	for len(frames) > 0 {
		last := len(frames) - 1
		if frames[last].index >= len(frames[last].entries) {
			// Every skipped name in this directory shares the frame descriptor.
			// It is closed here, before the next directory is entered, so the
			// walk does not keep one descriptor per name or per directory.
			fd := frames[last].fd
			if err := recheckSkipEntries(fd, skips); err != nil {
				return err
			}
			frames[last].fd = -1
			frames = frames[:last]
			_ = unix.Close(fd)
			continue
		}
		entry := frames[last].entries[frames[last].index]
		frames[last].index++
		parent := frames[last]
		next, err := archiveListedEntry(w, parent.fd, parent.path, parent.rel, entry, originalSize, skips)
		if err != nil {
			return err
		}
		if next != nil {
			frames = append(frames, *next)
		}
	}
	return verifyArchiveSkipJournal(payloadDir, skips)
}

func closeArchiveFrames(frames []archiveDirFrame) {
	for i := range frames {
		if frames[i].fd >= 0 {
			_ = unix.Close(frames[i].fd)
			frames[i].fd = -1
		}
	}
}

func archiveListedEntry(w *tar.Writer, dirfd int, parentPath, parentRel string, entry fs.DirEntry, originalSize *int64, skips *archiveSkipJournal) (*archiveDirFrame, error) {
	name := entry.Name()
	if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
		return nil, fmt.Errorf("task archive entry %q has an invalid name", name)
	}
	path := filepath.Join(parentPath, name)
	rel := name
	if parentRel != "" {
		rel = parentRel + "/" + name
	}
	kind, err := classifyArchiveEntry(dirfd, entry, path)
	if err != nil {
		return nil, err
	}
	switch kind {
	case archiveKindSymlink, archiveKindSpecial:
		// The directory listing is stale by the time this entry is visited.
		// A FIFO swapped for a regular file must be archived; any other type
		// change fails the archive. Skipping from the cached type would let
		// stage.commit delete a file that never entered the archive.
		if err := archiveReparseError(path); err != nil {
			if errors.Is(err, errTaskArchiveSkipSymlink) || errors.Is(err, errTaskArchiveSkipSpecial) {
				if noteErr := rememberSkippedName(dirfd, name, path, skips); noteErr != nil {
					return nil, noteErr
				}
				if errors.Is(err, errTaskArchiveSkipSymlink) {
					logTaskArchiveSkipSymlink(path)
				} else {
					logTaskArchiveSkipSpecial(path)
				}
				return nil, nil
			}
			return nil, err
		}
		return refreshSkippedEntry(w, dirfd, name, path, rel, entry, originalSize, skips)
	case archiveKindDirectory:
		return openArchiveDirectory(w, dirfd, name, path, rel, skips)
	default:
		// The listing and the open are different lookups. A process that kept
		// its cwd after staging can swap this name before openat.
		if taskArchiveBeforeOpen != nil {
			taskArchiveBeforeOpen(path)
		}
		return nil, archiveRegularChild(w, dirfd, name, path, rel, originalSize, false, skips)
	}
}

func openArchiveDirectory(w *tar.Writer, dirfd int, name, path, rel string, skips *archiveSkipJournal) (*archiveDirFrame, error) {
	fd, err := openatArchive(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC)
	if err != nil {
		if openFailedAsSymlink(dirfd, name, err) {
			if noteErr := rememberSkippedName(dirfd, name, path, skips); noteErr != nil {
				return nil, noteErr
			}
			logTaskArchiveSkipSymlink(path)
			return nil, nil
		}
		return nil, &os.PathError{Op: "openat", Path: path, Err: err}
	}
	info, err := fileInfoFromFD(fd, path)
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	if !info.IsDir() {
		_ = unix.Close(fd)
		return nil, errTaskArchiveDirectory(path)
	}
	if err := writeTaskArchiveHeader(w, info, rel); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	entries, err := readDirFD(fd, path)
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return &archiveDirFrame{fd: fd, path: path, rel: rel, entries: entries}, nil
}

func archiveRegularChild(w *tar.Writer, dirfd int, name, path, rel string, originalSize *int64, recheckedRegular bool, skips *archiveSkipJournal) error {
	fd, err := openatArchive(dirfd, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW)
	if err != nil {
		return classifyRegularOpenError(dirfd, name, path, err, recheckedRegular, skips)
	}
	info, err := fileInfoFromFD(fd, path)
	if err != nil {
		_ = unix.Close(fd)
		return err
	}
	if info.IsDir() {
		// Listed as a file, so this walk will not descend. Skipping the
		// directory would drop its children and still let the archive succeed.
		_ = unix.Close(fd)
		return errTaskArchiveDirectory(path)
	}
	if !info.Mode().IsRegular() {
		_ = unix.Close(fd)
		// fstatat already committed to archiving a regular file. A socket or
		// FIFO in its place is a type change, not a skip: skipping would let
		// the archive succeed after the promised rollback.
		if recheckedRegular {
			return &os.PathError{Op: "open", Path: path, Err: errTaskArchiveTypeChanged}
		}
		if noteErr := rememberSkippedName(dirfd, name, path, skips); noteErr != nil {
			return noteErr
		}
		logTaskArchiveSkipSpecial(path)
		return nil
	}
	// Regular-file reads must not observe O_NONBLOCK. The flag is only there
	// so open of a raced-in FIFO returns.
	if err := setArchiveBlocking(fd); err != nil {
		_ = unix.Close(fd)
		return &os.PathError{Op: "setnonblock", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(fd), path)
	if file == nil {
		_ = unix.Close(fd)
		return &os.PathError{Op: "open", Path: path, Err: unix.EBADF}
	}
	return storeOpenedTaskArchiveFile(w, file, info, rel, originalSize)
}

func classifyRegularOpenError(dirfd int, name, path string, err error, recheckedRegular bool, skips *archiveSkipJournal) error {
	switch {
	case openFailedAsSymlink(dirfd, name, err):
		if recheckedRegular {
			return &os.PathError{Op: "openat", Path: path, Err: errTaskArchiveTypeChanged}
		}
		if noteErr := rememberSkippedName(dirfd, name, path, skips); noteErr != nil {
			return noteErr
		}
		logTaskArchiveSkipSymlink(path)
		return nil
	case errors.Is(err, unix.ENXIO):
		// A unix socket path fails open with ENXIO. Some systems also return
		// ENXIO for a FIFO that has no writer. There is no descriptor to copy.
		// ENXIO after fstatat confirmed a regular file is a later type change.
		if recheckedRegular {
			return &os.PathError{Op: "openat", Path: path, Err: errTaskArchiveTypeChanged}
		}
		if noteErr := rememberSkippedName(dirfd, name, path, skips); noteErr != nil {
			return noteErr
		}
		logTaskArchiveSkipSpecial(path)
		return nil
	case errors.Is(err, unix.EISDIR):
		return errTaskArchiveDirectory(path)
	case errors.Is(err, unix.EACCES):
		// Mode 000 on a FIFO fails open before fstat. A FIFO confirmed without
		// following a link is skipped; any other EACCES still fails the archive.
		var st unix.Stat_t
		if statErr := fstatatNoFollow(dirfd, name, &st); statErr == nil && st.Mode&unix.S_IFMT == unix.S_IFIFO {
			if recheckedRegular {
				return &os.PathError{Op: "openat", Path: path, Err: errTaskArchiveTypeChanged}
			}
			if noteErr := rememberSkippedStat(dirfd, name, path, &st, skips); noteErr != nil {
				return noteErr
			}
			logTaskArchiveSkipSpecial(path)
			return nil
		}
	}
	return &os.PathError{Op: "openat", Path: path, Err: err}
}

// openFailedAsSymlink reports whether O_NOFOLLOW rejected a final symlink.
// Linux returns ELOOP. NetBSD returns EFTYPE, which is only a symlink when
// fstatat says so: that errno is also used for other file-type mismatches.
func openFailedAsSymlink(dirfd int, name string, err error) bool {
	if errors.Is(err, unix.ELOOP) {
		return true
	}
	return openErrEFTYPEIsSymlink(dirfd, name, err)
}

// refreshSkippedEntry stats a listed symlink or special file before leaving
// it out. The listing type is only kept when fstatat reports that same type.
// A regular file or a directory is archived from this stat; any other change
// fails the archive.
func refreshSkippedEntry(w *tar.Writer, dirfd int, name, path, rel string, entry fs.DirEntry, originalSize *int64, skips *archiveSkipJournal) (*archiveDirFrame, error) {
	var st unix.Stat_t
	if err := fstatatNoFollow(dirfd, name, &st); err != nil {
		return nil, &os.PathError{Op: "fstatat", Path: path, Err: err}
	}
	if specialTypeUnchanged(&st, entry.Type()) {
		// The directory descriptor stays open until this directory's entries are
		// done, including a later sibling that can replace a confirmed FIFO.
		// The name is checked again on that descriptor before it is closed.
		if err := rememberSkippedStat(dirfd, name, path, &st, skips); err != nil {
			return nil, err
		}
		if st.Mode&unix.S_IFMT == unix.S_IFLNK {
			// 归档格式端到端只支持普通文件与目录（解包端对其它类型直接报错），
			// 无法还原符号链接。跳过而非整包失败：不读取链接目标，也不写入 symlink 条目。
			logTaskArchiveSkipSymlink(path)
		} else {
			// A FIFO, socket, or device confirmed here is not opened.
			// FIFOs could block open; sockets make tar.FileInfoHeader fail.
			logTaskArchiveSkipSpecial(path)
		}
		return nil, nil
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		if taskArchiveBeforeOpen != nil {
			taskArchiveBeforeOpen(path)
		}
		return nil, archiveRegularChild(w, dirfd, name, path, rel, originalSize, true, skips)
	case unix.S_IFDIR:
		return openArchiveDirectory(w, dirfd, name, path, rel, skips)
	default:
		return nil, &os.PathError{Op: "open", Path: path, Err: errTaskArchiveTypeChanged}
	}
}

// specialTypeUnchanged reports whether st is still the skippable type from
// the listing. An unknown directory type has no cached type to compare, so
// only a regular file or a directory counts as a change.
func specialTypeUnchanged(st *unix.Stat_t, listed fs.FileMode) bool {
	if listed == ^fs.FileMode(0) {
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFREG, unix.S_IFDIR:
			return false
		default:
			return true
		}
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		return listed&fs.ModeSymlink != 0
	case unix.S_IFIFO:
		return listed&fs.ModeSymlink == 0 && listed&fs.ModeNamedPipe != 0
	case unix.S_IFSOCK:
		return listed&fs.ModeSymlink == 0 && listed&fs.ModeSocket != 0
	case unix.S_IFCHR:
		return listed&fs.ModeSymlink == 0 && listed&fs.ModeCharDevice != 0
	case unix.S_IFBLK:
		return listed&fs.ModeSymlink == 0 && listed&fs.ModeDevice != 0 && listed&fs.ModeCharDevice == 0
	default:
		return false
	}
}

func classifyArchiveEntry(dirfd int, entry fs.DirEntry, path string) (archiveEntryKind, error) {
	mode := entry.Type()
	if mode == ^fs.FileMode(0) {
		var st unix.Stat_t
		if err := fstatatNoFollow(dirfd, entry.Name(), &st); err != nil {
			return 0, &os.PathError{Op: "fstatat", Path: path, Err: err}
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFLNK:
			return archiveKindSymlink, nil
		case unix.S_IFDIR:
			return archiveKindDirectory, nil
		case unix.S_IFREG:
			return archiveKindRegular, nil
		default:
			return archiveKindSpecial, nil
		}
	}
	switch {
	case mode&os.ModeSymlink != 0:
		return archiveKindSymlink, nil
	case mode.IsDir():
		return archiveKindDirectory, nil
	case mode&(os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice|os.ModeIrregular) != 0:
		return archiveKindSpecial, nil
	default:
		return archiveKindRegular, nil
	}
}

func openArchiveRoot(path string) (int, error) {
	for {
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return -1, &os.PathError{Op: "open", Path: path, Err: err}
		}
		return fd, nil
	}
}

func openatArchive(dirfd int, name string, flags int) (int, error) {
	for {
		fd, err := unix.Openat(dirfd, name, flags, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return fd, err
	}
}

func fstatatNoFollow(dirfd int, name string, st *unix.Stat_t) error {
	for {
		err := unix.Fstatat(dirfd, name, st, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err
	}
}

func setArchiveBlocking(fd int) error {
	for {
		err := unix.SetNonblock(fd, false)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err
	}
}

func dupOSFile(fd int, name string) (*os.File, error) {
	dup, err := dupFD(fd)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(dup), name)
	if file == nil {
		_ = unix.Close(dup)
		return nil, unix.EBADF
	}
	return file, nil
}

func readDirFD(fd int, name string) ([]fs.DirEntry, error) {
	file, err := dupOSFile(fd, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	entries, err := file.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}

func fileInfoFromFD(fd int, name string) (fs.FileInfo, error) {
	file, err := dupOSFile(fd, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}
