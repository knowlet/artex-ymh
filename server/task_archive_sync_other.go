//go:build !unix && !windows

package server

import (
	"errors"
	"os"
)

func syncArchiveDir(dir string) error {
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := file.Sync()
	return errors.Join(syncErr, file.Close())
}
