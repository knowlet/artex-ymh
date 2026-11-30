package server

import (
	"errors"
	"io/fs"
	"os"
	"testing"
)

func TestCloudReparseTagIsNotSkipped(t *testing.T) {
	t.Cleanup(func() { taskArchiveReparseLookup = nil })
	taskArchiveReparseLookup = func(path string) (archiveFreshStat, error) {
		if path != "placeholder" {
			return archiveFreshStat{fresh: true}, nil
		}
		return archiveFreshStat{fresh: true, isReparse: true, tag: archiveReparseTagCloud}, nil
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

	taskArchiveReparseLookup = func(string) (archiveFreshStat, error) {
		return archiveFreshStat{fresh: true, isReparse: true, tag: archiveReparseTagSymlink}, nil
	}
	_, err := nonUnixArchiveAction("link", false, os.ModeSymlink)
	if !errors.Is(err, errTaskArchiveSkipSymlink) {
		t.Fatalf("symlink tag error = %v", err)
	}

	taskArchiveReparseLookup = func(string) (archiveFreshStat, error) {
		return archiveFreshStat{fresh: true, isReparse: true, isDir: true, tag: archiveReparseTagMountPoint}, nil
	}
	_, err = nonUnixArchiveAction("junction", true, os.ModeDir|os.ModeIrregular)
	if !errors.Is(err, errTaskArchiveSkipSymlink) {
		t.Fatalf("directory junction error = %v", err)
	}

	// A cleared lookup would call FindFirstFile on Windows. These names are not
	// created, so the stub has to report "not a reparse point" itself.
	taskArchiveReparseLookup = func(path string) (archiveFreshStat, error) {
		return archiveFreshStat{fresh: true, isDir: path == "dir"}, nil
	}
	action, err := nonUnixArchiveAction("pipe", false, os.ModeNamedPipe)
	if err != nil || action != archiveWalkSkipSpecial {
		t.Fatalf("named pipe action = %v, %v", action, err)
	}
	action, err = nonUnixArchiveAction("odd", false, os.ModeIrregular)
	if err != nil || action != archiveWalkFile {
		t.Fatalf("cleared irregular reparse action = %v, %v", action, err)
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

func TestFreshArchiveStatClassifiesCurrentAttributes(t *testing.T) {
	t.Cleanup(func() { taskArchiveReparseLookup = nil })
	taskArchiveReparseLookup = func(string) (archiveFreshStat, error) {
		return archiveFreshStat{fresh: true}, nil
	}
	for _, tc := range []struct {
		name string
		mode fs.FileMode
	}{
		{name: "symlink", mode: os.ModeSymlink},
		{name: "cloud", mode: os.ModeIrregular},
		{name: "socket", mode: os.ModeSocket},
	} {
		t.Run(tc.name+" now file", func(t *testing.T) {
			action, err := nonUnixArchiveAction(tc.name, false, tc.mode)
			if err != nil || action != archiveWalkFile {
				t.Fatalf("action = %v, %v; want the replacement archived", action, err)
			}
		})
	}
	action, err := nonUnixArchiveAction("listed-dir", true, os.ModeDir|os.ModeIrregular)
	if err != nil || action != archiveWalkFile {
		t.Fatalf("listed directory now a file = %v, %v", action, err)
	}

	taskArchiveReparseLookup = func(string) (archiveFreshStat, error) {
		return archiveFreshStat{fresh: true, isDir: true}, nil
	}
	for _, tc := range []struct {
		name string
		mode fs.FileMode
	}{
		{name: "symlink", mode: os.ModeSymlink},
		{name: "cloud", mode: os.ModeIrregular},
	} {
		t.Run(tc.name+" now directory", func(t *testing.T) {
			_, err := nonUnixArchiveAction(tc.name, false, tc.mode)
			if !errors.Is(err, errTaskArchiveReplacedByDirectory) {
				t.Fatalf("error = %v, want a directory the walk cannot descend", err)
			}
		})
	}
	action, err = nonUnixArchiveAction("dir", true, os.ModeDir)
	if err != nil || action != archiveWalkDir {
		t.Fatalf("directory that is still a directory = %v, %v", action, err)
	}

	taskArchiveReparseLookup = func(string) (archiveFreshStat, error) {
		return archiveFreshStat{fresh: true, isReparse: true, tag: archiveReparseTagAFUnix}, nil
	}
	action, err = nonUnixArchiveAction("sock", false, os.ModeSocket)
	if err != nil || action != archiveWalkSkipSpecial {
		t.Fatalf("AF_UNIX action = %v, %v", action, err)
	}
}
