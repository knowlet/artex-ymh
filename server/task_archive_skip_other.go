//go:build !unix && !windows

package server

import "os"

// recordSkippedArchivePath fails closed. plan9 and js cannot identify a
// directory or a reparse tag, so a skipped name cannot be checked again
// without a path lookup that this archive no longer trusts.
func recordSkippedArchivePath(path string, _ *archiveSkipJournal) error {
	return &os.PathError{Op: "stat", Path: path, Err: errTaskArchiveSkipUnverified}
}

func verifyArchiveSkipJournal(root string, skips *archiveSkipJournal) error {
	if skips == nil || len(skips.Entries) == 0 {
		return nil
	}
	return &os.PathError{Op: "stat", Path: root, Err: errTaskArchiveSkipUnverified}
}
