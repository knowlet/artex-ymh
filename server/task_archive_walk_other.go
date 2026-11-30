//go:build !unix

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
func archivePayloadFiles(w *tar.Writer, payloadDir string, originalSize *int64) error {
	return filepath.WalkDir(payloadDir, func(current string, entry fs.DirEntry, walkErr error) error {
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
				logTaskArchiveSkipSymlink(current)
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			return err
		}
		switch action {
		case archiveWalkSkipSymlink:
			// 归档格式端到端只支持普通文件与目录（解包端对其它类型直接报错），
			// 无法还原符号链接。跳过而非整包失败：不读取链接目标，也不写入 symlink 条目。
			logTaskArchiveSkipSymlink(current)
			return nil
		case archiveWalkSkipSpecial:
			// A FIFO, socket, or device already visible here is not opened.
			logTaskArchiveSkipSpecial(current)
			return nil
		case archiveWalkDir:
			return writeTaskArchiveHeader(w, info, relative)
		}
		if taskArchiveBeforeOpen != nil {
			taskArchiveBeforeOpen(current)
		}
		input, info, err := openTaskArchiveRegular(current)
		if err != nil {
			if errors.Is(err, errTaskArchiveSkipSymlink) {
				logTaskArchiveSkipSymlink(current)
				return nil
			}
			if errors.Is(err, errTaskArchiveSkipSpecial) {
				logTaskArchiveSkipSpecial(current)
				return nil
			}
			return err
		}
		return storeOpenedTaskArchiveFile(w, input, info, relative, originalSize)
	})
}
