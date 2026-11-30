//go:build !unix && !windows

package server

import (
	"errors"
	"os"
)

func captureArchiveFileID(string) (archiveFileID, error) {
	return archiveFileID{}, errArchiveIdentityUnsupported
}

func archivePathHasID(string, archiveFileID) (bool, error) {
	return false, errArchiveIdentityUnsupported
}

func findArchiveFileID(string, archiveFileID) (string, int, error) {
	return "", 0, errArchiveIdentityUnsupported
}

func syncArchiveDir(dir string) error {
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := file.Sync()
	return errors.Join(syncErr, file.Close())
}
