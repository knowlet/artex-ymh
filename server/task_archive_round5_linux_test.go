//go:build linux

package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	pgdb "github.com/Autumn-27/artex/db"
	"golang.org/x/sys/unix"
)

// TestTaskArchiveSkipLongPathSeesReplacement replaces a skipped FIFO whose
// path does not fit in PATH_MAX. A path Lstat returns ENAMETOOLONG and cannot
// see the replacement. The check has to use the parent directory descriptor.
func TestTaskArchiveSkipLongPathSeesReplacement(t *testing.T) {
	const want = 4357
	parts := longArchiveParts(want)
	parts[len(parts)-1] = "a.fifo"
	payload := t.TempDir()
	if err := os.WriteFile(filepath.Join(payload, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	fd, err := openArchiveRoot(payload)
	if err != nil {
		t.Fatal(err)
	}
	dirfd := fd
	defer func() { _ = unix.Close(fd) }()
	for i, part := range parts {
		last := i == len(parts)-1
		if !last {
			if err := mkdiratArchive(dirfd, part, 0o755); err != nil {
				t.Fatal(err)
			}
			next, err := openatArchive(dirfd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC)
			if err != nil {
				t.Fatal(err)
			}
			if dirfd != fd {
				_ = unix.Close(dirfd)
			}
			dirfd = next
			continue
		}
		if err := unix.Mkfifoat(dirfd, part, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if dirfd != fd {
		_ = unix.Close(dirfd)
	}
	full := filepath.Join(append([]string{payload}, parts...)...)
	if _, err := os.Lstat(full); !errors.Is(err, syscall.ENAMETOOLONG) {
		t.Fatalf("lstat of %d-byte path = %v, want ENAMETOOLONG", len(full), err)
	}

	archive := filepath.Join(t.TempDir(), "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	_, skips, err := writeTaskArchiveWithin(t, archive, payload, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(skips.Entries) != 1 || skips.Entries[0].Name != "a.fifo" {
		t.Fatalf("skips = %+v", skips.Entries)
	}

	dirfd = fd
	for i, part := range parts[:len(parts)-1] {
		next, err := openatArchive(dirfd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC)
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			_ = unix.Close(dirfd)
		}
		dirfd = next
	}
	defer func() {
		if dirfd != fd {
			_ = unix.Close(dirfd)
		}
	}()
	leaf := parts[len(parts)-1]
	if err := unix.Unlinkat(dirfd, leaf, 0); err != nil {
		t.Fatal(err)
	}
	filefd, err := unix.Openat(dirfd, leaf, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(filefd), leaf)
	if _, err := file.Write([]byte("replaced")); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := verifyArchiveSkipJournal(payload, skips); !errors.Is(err, errTaskArchiveTypeChanged) {
		t.Fatalf("verify of the long-path replacement = %v", err)
	}
}

func TestTaskArchiveSkipDoesNotHoldDescriptorPerName(t *testing.T) {
	payload := t.TempDir()
	const names = 48
	for i := 0; i < names; i++ {
		if err := os.Symlink("nowhere", filepath.Join(payload, fmt.Sprintf("link-%02d", i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(payload, "z.txt"), []byte("z"), 0o600); err != nil {
		t.Fatal(err)
	}
	var lim unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &lim); err != nil {
		t.Fatal(err)
	}
	orig := lim
	t.Cleanup(func() {
		taskArchiveBeforeOpen = nil
		if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &orig); err != nil {
			t.Errorf("restore nofile limit: %v", err)
		}
	})
	open := openFDCount()
	if open < 0 {
		t.Fatal("open file descriptors are not visible")
	}
	lim.Cur = uint64(open + 24)
	if lim.Cur > lim.Max {
		t.Fatalf("nofile hard limit %d is below the open count %d", lim.Max, open)
	}
	if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &lim); err != nil {
		t.Fatal(err)
	}
	during := -1
	taskArchiveBeforeOpen = func(path string) {
		if filepath.Base(path) != "z.txt" {
			return
		}
		during = openFDCount()
	}
	archive := filepath.Join(t.TempDir(), "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	_, skips, err := writeTaskArchiveWithin(t, archive, payload, snapshot)
	if err != nil {
		t.Fatalf("archive with %d symlinks: %v", names, err)
	}
	if len(skips.Entries) != names {
		t.Fatalf("recorded %d skips, want %d", len(skips.Entries), names)
	}
	if during < 0 {
		t.Fatal("descriptor count was not sampled during the walk")
	}
	// The archive file and the directory frames are open. One descriptor per
	// symlink would not fit in the 24 spare descriptors.
	if during-open > 24 {
		t.Fatalf("open descriptors during walk = %d, before = %d", during, open)
	}
}
