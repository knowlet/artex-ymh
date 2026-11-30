//go:build !unix && !windows

package server

import (
	"archive/tar"
	"errors"
	"io/fs"
	"path/filepath"
)

// archivePayloadFiles walks payloadDir by path. Unix walks from a directory
// descriptor instead; this build has no openat. A listed file that opens as a
// directory still fails the archive. Reparse tags are resolved before a
// directory is descended and before a non-regular file is skipped.
func archivePayloadFiles(w *tar.Writer, payloadDir string, originalSize *int64, skips *archiveSkipJournal) error {
	if skips == nil {
		return errors.New("nil task archive skip journal")
	}
	err := filepath.WalkDir(payloadDir, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(payloadDir, current)
		if err != nil || relative == "." {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		action, err := nonUnixArchiveAction(current, entry.IsDir(), info.Mode())
		if err != nil {
			if errors.Is(err, errTaskArchiveSkipSymlink) {
				return skipArchiveWalkEntry(current, entry, true, skips)
			}
			return err
		}
		switch action {
		case archiveWalkSkipSymlink:
			// 归档格式端到端只支持普通文件与目录（解包端对其它类型直接报错），
			// 无法还原符号链接。跳过而非整包失败：不读取链接目标，也不写入 symlink 条目。
			return skipArchiveWalkEntry(current, entry, true, skips)
		case archiveWalkSkipSpecial:
			// A FIFO, socket, or device already visible here is not opened.
			return skipArchiveWalkEntry(current, entry, false, skips)
		case archiveWalkDir:
			return writeTaskArchiveHeader(w, info, relative)
		}
		if taskArchiveBeforeOpen != nil {
			taskArchiveBeforeOpen(current)
		}
		input, opened, err := openTaskArchiveRegular(current)
		if err != nil {
			if errors.Is(err, errTaskArchiveSkipSymlink) {
				return skipArchiveWalkEntry(current, entry, true, skips)
			}
			if errors.Is(err, errTaskArchiveSkipSpecial) {
				return skipArchiveWalkEntry(current, entry, false, skips)
			}
			return err
		}
		if err := storeOpenedTaskArchiveFile(w, input, opened, relative, originalSize); err != nil {
			return err
		}
		// The listing said this was a directory. WalkDir would still ReadDir
		// it, but the replacement is a file and has already been archived.
		if entry.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return err
	}
	return verifyArchiveSkipJournal(payloadDir, skips)
}

func skipArchiveWalkEntry(path string, entry fs.DirEntry, symlink bool, skips *archiveSkipJournal) error {
	if err := recordSkippedArchivePath(path, skips); err != nil {
		return err
	}
	if symlink {
		logTaskArchiveSkipSymlink(path)
	} else {
		logTaskArchiveSkipSpecial(path)
	}
	// A listed directory that is now a symlink or special file must not be
	// descended into. WalkDir uses the cached directory bit.
	if entry.IsDir() {
		return fs.SkipDir
	}
	return nil
}
