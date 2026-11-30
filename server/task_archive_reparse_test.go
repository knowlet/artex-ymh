package server

import (
	"errors"
	"io/fs"
	"os"
	"testing"
)

func TestCloudReparseTagIsNotSkipped(t *testing.T) {
	t.Cleanup(func() { taskArchiveReparseLookup = nil })
	taskArchiveReparseLookup = func(path string) (uint32, bool, error) {
		if path != "placeholder" {
			return 0, false, nil
		}
		return archiveReparseTagCloud, true, nil
	}
	for _, tc := range []struct {
		name  string
		isDir bool
		mode  fs.FileMode
	}{
		{name: "file", mode: os.ModeIrregular},
		{name: "directory", isDir: true, mode: os.ModeDir | os.ModeIrregular},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := nonUnixArchiveAction("placeholder", tc.isDir, tc.mode)
			if !errors.Is(err, errTaskArchiveReparsePoint) {
				t.Fatalf("action error = %v, want reparse point", err)
			}
		})
	}

	taskArchiveReparseLookup = func(string) (uint32, bool, error) {
		return archiveReparseTagSymlink, true, nil
	}
	_, err := nonUnixArchiveAction("link", false, os.ModeSymlink)
	if !errors.Is(err, errTaskArchiveSkipSymlink) {
		t.Fatalf("symlink tag error = %v", err)
	}

	taskArchiveReparseLookup = func(string) (uint32, bool, error) {
		return archiveReparseTagMountPoint, true, nil
	}
	_, err = nonUnixArchiveAction("junction", true, os.ModeDir|os.ModeIrregular)
	if !errors.Is(err, errTaskArchiveSkipSymlink) {
		t.Fatalf("directory junction error = %v", err)
	}

	taskArchiveReparseLookup = nil
	action, err := nonUnixArchiveAction("pipe", false, os.ModeNamedPipe)
	if err != nil || action != archiveWalkSkipSpecial {
		t.Fatalf("named pipe action = %v, %v", action, err)
	}
	action, err = nonUnixArchiveAction("odd", false, os.ModeIrregular)
	if err != nil || action != archiveWalkSkipSpecial {
		t.Fatalf("irregular non-reparse action = %v, %v", action, err)
	}
	action, err = nonUnixArchiveAction("dir", true, os.ModeDir)
	if err != nil || action != archiveWalkDir {
		t.Fatalf("directory action = %v, %v", action, err)
	}
	action, err = nonUnixArchiveAction("file", false, 0o644)
	if err != nil || action != archiveWalkFile {
		t.Fatalf("file action = %v, %v", action, err)
	}
}
