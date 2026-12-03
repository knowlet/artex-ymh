//go:build !unix

package server

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

func extractArchiveEntry(destination, clean string, header *tar.Header, r io.Reader) error {
	target := filepath.Join(destination, clean)
	switch header.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(target, archiveDirMode)
	case tar.TypeReg, tar.TypeRegA:
		if err := os.MkdirAll(filepath.Dir(target), archiveDirMode); err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(header.Mode)&0o777)
		if err != nil {
			return err
		}
		_, copyErr := io.CopyN(output, r, header.Size)
		closeErr := output.Close()
		return errors.Join(copyErr, closeErr)
	default:
		return fmt.Errorf("unsupported task archive entry type %d", header.Typeflag)
	}
}
