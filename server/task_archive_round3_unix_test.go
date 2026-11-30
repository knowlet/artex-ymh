//go:build unix

package server

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	pgdb "github.com/Autumn-27/artex/db"
	"golang.org/x/sys/unix"
)

// TestTaskArchiveRechecksListedSpecial stats a listed FIFO again before
// skipping it. The replacement is made while an earlier sibling is archived.
func TestTaskArchiveRechecksListedSpecial(t *testing.T) {
	t.Run("regular file", func(t *testing.T) {
		archive, checksum, err := archiveAfterListedFIFOSwap(t, func(victim string) {
			if err := os.Remove(victim); err != nil {
				t.Errorf("remove fifo: %v", err)
				return
			}
			if err := os.WriteFile(victim, []byte("fresh bytes"), 0o600); err != nil {
				t.Errorf("write replacement: %v", err)
			}
		})
		if err != nil {
			t.Fatalf("archive: %v", err)
		}
		extracted := extractArchiveForTest(t, archive, checksum)
		assertRestored(t, extracted, map[string]string{
			"0-early.txt":   "early",
			"b-keep.txt":    "keep",
			"a-victim.fifo": "fresh bytes",
		})
	})

	t.Run("directory", func(t *testing.T) {
		archive, checksum, err := archiveAfterListedFIFOSwap(t, func(victim string) {
			if err := os.Remove(victim); err != nil {
				t.Errorf("remove fifo: %v", err)
				return
			}
			if err := os.Mkdir(victim, 0o755); err != nil {
				t.Errorf("mkdir replacement: %v", err)
				return
			}
			if err := os.WriteFile(filepath.Join(victim, "secret.txt"), []byte("kept-dir"), 0o600); err != nil {
				t.Errorf("write directory contents: %v", err)
			}
		})
		if err != nil {
			t.Fatalf("archive: %v", err)
		}
		extracted := extractArchiveForTest(t, archive, checksum)
		assertRestored(t, extracted, map[string]string{
			"0-early.txt":              "early",
			"b-keep.txt":               "keep",
			"a-victim.fifo/secret.txt": "kept-dir",
		})
	})

	t.Run("other type", func(t *testing.T) {
		var ln net.Listener
		t.Cleanup(func() {
			if ln != nil {
				_ = ln.Close()
			}
		})
		payload := t.TempDir()
		t.Chdir(payload)
		if err := os.WriteFile("0-early.txt", []byte("early"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("b-keep.txt", []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo("a-victim.fifo", 0o600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { taskArchiveBeforeOpen = nil })
		var swapErr error
		taskArchiveBeforeOpen = func(path string) {
			if filepath.Base(path) != "0-early.txt" {
				return
			}
			victim := filepath.Join(filepath.Dir(path), "a-victim.fifo")
			if err := os.Remove(victim); err != nil {
				swapErr = err
				return
			}
			var err error
			ln, err = net.Listen("unix", "a-victim.fifo")
			swapErr = err
		}
		archive := filepath.Join(t.TempDir(), "archive.tar.zst")
		snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
		_, _, err := writeTaskArchiveWithin(t, archive, payload, snapshot)
		if swapErr != nil {
			t.Fatalf("swap fifo for socket: %v", swapErr)
		}
		if !errors.Is(err, errTaskArchiveTypeChanged) {
			t.Fatalf("archive error = %v, want a listed FIFO whose type changed", err)
		}
		if _, statErr := os.Lstat(filepath.Join(payload, "b-keep.txt")); statErr != nil {
			t.Fatal(statErr)
		}
	})
}

func archiveAfterListedFIFOSwap(t *testing.T, swap func(victim string)) (string, string, error) {
	t.Helper()
	payload := t.TempDir()
	if err := os.WriteFile(filepath.Join(payload, "0-early.txt"), []byte("early"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payload, "b-keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(payload, "a-victim.fifo")
	if err := syscall.Mkfifo(victim, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { taskArchiveBeforeOpen = nil })
	taskArchiveBeforeOpen = func(path string) {
		if filepath.Base(path) != "0-early.txt" {
			return
		}
		swap(filepath.Join(filepath.Dir(path), "a-victim.fifo"))
	}
	archive := filepath.Join(t.TempDir(), "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	checksum, _, err := writeTaskArchiveWithin(t, archive, payload, snapshot)
	return archive, checksum, err
}

func extractArchiveForTest(t *testing.T, archive, checksum string) string {
	t.Helper()
	extracted := filepath.Join(t.TempDir(), "restore")
	if err := extractTaskArchivePackage(archive, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	return extracted
}

func assertRestored(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Fatalf("restored %s = %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestTaskArchiveFailsOnCloudReparseTag(t *testing.T) {
	dataDir := t.TempDir()
	taskID := "42"
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(taskDir, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(taskDir, "cloud.dat")
	if err := os.Symlink("nowhere", link); err != nil {
		t.Fatal(err)
	}
	stage, err := stageTaskArchiveFiles(dataDir, 1, taskID, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { taskArchiveReparseLookup = nil })
	taskArchiveReparseLookup = func(path string) (archiveFreshStat, error) {
		if filepath.Base(path) != "cloud.dat" {
			return archiveFreshStat{}, nil
		}
		return archiveFreshStat{fresh: true, isReparse: true, tag: archiveReparseTagCloud}, nil
	}
	archivePath := taskArchivePath(dataDir, 1, taskID)
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42, ExplorationID: 7}
	_, _, err = writeTaskArchiveWithin(t, archivePath, stage.payload, snapshot)
	if err != nil {
		if rbErr := stage.rollback(); rbErr != nil {
			t.Fatalf("archive: %v; rollback: %v", err, rbErr)
		}
	} else if commitErr := stage.commit(); commitErr != nil {
		t.Fatal(commitErr)
	}
	if !errors.Is(err, errTaskArchiveReparsePoint) {
		t.Fatalf("archive error = %v, want an unsupported reparse tag", err)
	}
	if _, statErr := os.Lstat(link); statErr != nil {
		t.Fatalf("reparse target after the failed archive: %v", statErr)
	}
	got, readErr := os.ReadFile(keep)
	if readErr != nil || string(got) != "keep" {
		t.Fatalf("restored keep.txt = %q, %v", got, readErr)
	}
}

func TestArchiveDupFDSetsCloexec(t *testing.T) {
	fd, err := openArchiveRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	dup, err := dupFD(fd)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dup)
	if dup == fd {
		t.Fatalf("dupFD returned the original descriptor %d", fd)
	}
	flags, err := unix.FcntlInt(uintptr(dup), unix.F_GETFD, 0)
	if err != nil {
		t.Fatal(err)
	}
	if flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("dup F_GETFD = %#x, FD_CLOEXEC is clear", flags)
	}
}

func TestTaskArchiveRestoresPathBeyondPATHMAX(t *testing.T) {
	const want = 4357
	parts := longArchiveParts(want)
	rel := strings.Join(parts, "/")
	if len(rel) != want {
		t.Fatalf("relative path is %d bytes", len(rel))
	}
	for _, part := range parts {
		if len(part) == 0 || len(part) > 255 {
			t.Fatalf("component length %d", len(part))
		}
	}
	payload := t.TempDir()
	body := []byte("restored-long")
	writeTreeAt(t, payload, parts, body)
	fullSource := filepath.Join(payload, filepath.FromSlash(rel))
	if _, err := os.Open(fullSource); !errors.Is(err, syscall.ENAMETOOLONG) {
		t.Fatalf("os.Open source (%d bytes) = %v, want ENAMETOOLONG", len(fullSource), err)
	}

	archive := filepath.Join(t.TempDir(), "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	fdsBefore := openFDCount()
	checksum, _, err := writeTaskArchiveWithin(t, archive, payload, snapshot)
	if err != nil {
		t.Fatalf("archive: %v", err)
	}
	extracted := filepath.Join(t.TempDir(), "restore")
	if err := extractTaskArchivePackage(archive, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	if fdsAfter := openFDCount(); fdsBefore >= 0 && fdsAfter != fdsBefore {
		t.Errorf("open file descriptors before=%d after=%d", fdsBefore, fdsAfter)
	}
	full := filepath.Join(extracted, filepath.FromSlash(rel))
	if _, err := os.Open(full); !errors.Is(err, syscall.ENAMETOOLONG) {
		t.Fatalf("os.Open restored (%d bytes) = %v, want ENAMETOOLONG", len(full), err)
	}
	got, err := readTreeAt(extracted, parts)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(body) {
		t.Fatalf("restored %q", got)
	}
}

func longArchiveParts(want int) []string {
	const comp = 200
	const file = "payload.bin"
	var parts []string
	length := 0
	for {
		sep := 0
		if len(parts) > 0 {
			sep = 1
		}
		if length+sep+comp+1+len(file) > want {
			break
		}
		parts = append(parts, strings.Repeat("a", comp))
		length += sep + comp
	}
	sep := 0
	if len(parts) > 0 {
		sep = 1
	}
	filler := want - (length + sep + 1 + len(file))
	parts = append(parts, strings.Repeat("b", filler))
	parts = append(parts, file)
	return parts
}

func writeTreeAt(t *testing.T, root string, parts []string, body []byte) {
	t.Helper()
	fd, err := openArchiveRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	dirfd := fd
	defer func() {
		if dirfd != fd {
			_ = unix.Close(dirfd)
		}
	}()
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
		filefd, err := unix.Openat(dirfd, part, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		file := os.NewFile(uintptr(filefd), part)
		_, writeErr := file.Write(body)
		closeErr := file.Close()
		if err := errors.Join(writeErr, closeErr); err != nil {
			t.Fatal(err)
		}
	}
}

func readTreeAt(root string, parts []string) ([]byte, error) {
	fd, err := openArchiveRoot(root)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	dirfd := fd
	for i, part := range parts {
		last := i == len(parts)-1
		flags := unix.O_RDONLY | unix.O_CLOEXEC
		if !last {
			flags |= unix.O_DIRECTORY | unix.O_NOFOLLOW
		}
		next, err := openatArchive(dirfd, part, flags)
		if dirfd != fd {
			_ = unix.Close(dirfd)
		}
		if err != nil {
			return nil, err
		}
		dirfd = next
		if last {
			file := os.NewFile(uintptr(next), part)
			body, readErr := io.ReadAll(file)
			closeErr := file.Close()
			return body, errors.Join(readErr, closeErr)
		}
	}
	return nil, errors.New("empty archive path")
}

// TestTaskArchiveFailsWhenSkippedFIFOBecomesFileDuringLaterSibling replaces a
// FIFO after fstatat has confirmed it and while a later sibling is copied.
// The archive must fail and the replacement must still be readable.
func TestTaskArchiveFailsWhenSkippedFIFOBecomesFileDuringLaterSibling(t *testing.T) {
	dataDir := t.TempDir()
	taskID := "42"
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(taskDir, "a-victim.fifo")
	if err := syscall.Mkfifo(victim, 0o600); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(taskDir, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := filepath.Join(taskDir, "z-later.txt")
	if err := os.WriteFile(later, []byte("later"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage, err := stageTaskArchiveFiles(dataDir, 1, taskID, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { taskArchiveBeforeOpen = nil })
	taskArchiveBeforeOpen = func(path string) {
		if filepath.Base(path) != "z-later.txt" {
			return
		}
		replaced := filepath.Join(filepath.Dir(path), "a-victim.fifo")
		if err := os.Remove(replaced); err != nil {
			t.Errorf("remove confirmed fifo: %v", err)
			return
		}
		if err := os.WriteFile(replaced, []byte("kept-late"), 0o600); err != nil {
			t.Errorf("write replacement: %v", err)
		}
	}
	archivePath := taskArchivePath(dataDir, 1, taskID)
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42, ExplorationID: 7}
	fdsBefore := openFDCount()
	_, _, err = writeTaskArchiveWithin(t, archivePath, stage.payload, snapshot)
	if err != nil {
		if rbErr := stage.rollback(); rbErr != nil {
			t.Fatalf("archive: %v; rollback: %v", err, rbErr)
		}
	} else if commitErr := stage.commit(); commitErr != nil {
		t.Fatal(commitErr)
	}
	if fdsAfter := openFDCount(); fdsBefore >= 0 && fdsAfter != fdsBefore {
		t.Errorf("open file descriptors before=%d after=%d", fdsBefore, fdsAfter)
	}
	if !errors.Is(err, errTaskArchiveTypeChanged) {
		t.Fatalf("archive error = %v, want the confirmed FIFO replaced by a file", err)
	}
	got, readErr := os.ReadFile(victim)
	if readErr != nil || string(got) != "kept-late" {
		t.Fatalf("replacement after the failed archive = %q, %v", got, readErr)
	}
	got, readErr = os.ReadFile(keep)
	if readErr != nil || string(got) != "keep" {
		t.Fatalf("restored keep.txt = %q, %v", got, readErr)
	}
}

// TestTaskArchiveSealFailureRollsBackReplacement replaces a skipped FIFO after
// the package is written and before the archive row is committed. The check
// fails, the move journal stays readable, and rollback restores the replacement.
func TestTaskArchiveSealFailureRollsBackReplacement(t *testing.T) {
	dataDir := t.TempDir()
	taskID := "42"
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(taskDir, "a-victim.fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage, err := stageTaskArchiveFiles(dataDir, 1, taskID, 7)
	if err != nil {
		t.Fatal(err)
	}
	archivePath := taskArchivePath(dataDir, 1, taskID)
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42, ExplorationID: 7}
	_, skips, err := writeTaskArchiveWithin(t, archivePath, stage.payload, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(stage.payload, "files", "tasks", taskID, "a-victim.fifo")
	if err := os.Remove(staged); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("kept-after"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The check runs before the archive row is committed. A replacement here
	// fails the archive and the stage stays until rollback restores it.
	if err := stage.sealSkips(skips); !errors.Is(err, errTaskArchiveTypeChanged) {
		t.Fatalf("seal error = %v, want the skipped FIFO replaced by a file", err)
	}
	raw, err := os.ReadFile(filepath.Join(stage.root, "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var journal archiveStageJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		t.Fatal(err)
	}
	if journal.Skips == nil || journal.Skips.Verified {
		t.Fatalf("skip journal = %+v, want an unverified record", journal.Skips)
	}
	if len(journal.Moves) != 1 || !journal.Moves[0].HasID {
		t.Fatalf("move journal = %+v, want the recorded workspace identity", journal.Moves)
	}
	if err := stage.rollback(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(taskDir, "a-victim.fifo"))
	if err != nil || string(got) != "kept-after" {
		t.Fatalf("restored replacement = %q, %v", got, err)
	}
}

// TestTaskArchiveTypeChangesAfterRecheckedRegularOpen replaces a listed FIFO
// with a regular file, then replaces that file with a socket before openat.
// ENXIO from that open must fail the archive.
func TestTaskArchiveTypeChangesAfterRecheckedRegularOpen(t *testing.T) {
	payload := t.TempDir()
	t.Chdir(payload)
	if err := os.WriteFile("0-early.txt", []byte("early"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("b-keep.txt", []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo("a-victim.fifo", 0o600); err != nil {
		t.Fatal(err)
	}
	var ln net.Listener
	t.Cleanup(func() {
		taskArchiveBeforeOpen = nil
		if ln != nil {
			_ = ln.Close()
		}
	})
	var swapErr error
	taskArchiveBeforeOpen = func(path string) {
		switch filepath.Base(path) {
		case "0-early.txt":
			if err := os.Remove("a-victim.fifo"); err != nil {
				swapErr = err
				return
			}
			swapErr = os.WriteFile("a-victim.fifo", []byte("temp"), 0o600)
		case "a-victim.fifo":
			if err := os.Remove("a-victim.fifo"); err != nil {
				swapErr = err
				return
			}
			ln, swapErr = net.Listen("unix", "a-victim.fifo")
		}
	}
	archive := filepath.Join(t.TempDir(), "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	_, _, err := writeTaskArchiveWithin(t, archive, payload, snapshot)
	if swapErr != nil {
		t.Fatalf("replace rechecked file with a socket: %v", swapErr)
	}
	if !errors.Is(err, errTaskArchiveTypeChanged) {
		t.Fatalf("archive error = %v, want a type change after the recheck", err)
	}
}

func TestTaskArchiveSkipFollowsRenamedParent(t *testing.T) {
	payload := t.TempDir()
	dir := filepath.Join(payload, "dir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "a.fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payload, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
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
	renamed := filepath.Join(payload, "renamed")
	if err := os.Rename(dir, renamed); err != nil {
		t.Fatal(err)
	}
	if err := verifyArchiveSkipJournal(payload, skips); err != nil {
		t.Fatalf("renamed parent: %v", err)
	}
	fifo := filepath.Join(renamed, "a.fifo")
	if err := os.Remove(fifo); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fifo, []byte("replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(payload, "dir", "a.fifo")); !os.IsNotExist(err) {
		t.Fatalf("old path after rename: %v", err)
	}
	if err := verifyArchiveSkipJournal(payload, skips); !errors.Is(err, errTaskArchiveTypeChanged) {
		t.Fatalf("verify after replacement under the renamed parent = %v", err)
	}
}

// TestTaskArchiveRollbackRestoresRenamedSkippedParent renames the staged
// workspace after a FIFO was skipped, then replaces that FIFO. Sealing fails,
// and rollback has to find the renamed directory by its recorded identity
// instead of deleting the stage when the original relative path is gone.
func TestTaskArchiveRollbackRestoresRenamedSkippedParent(t *testing.T) {
	dataDir := t.TempDir()
	taskID := "42"
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(taskDir, "a.fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage, err := stageTaskArchiveFiles(dataDir, 1, taskID, 7)
	if err != nil {
		t.Fatal(err)
	}
	archivePath := taskArchivePath(dataDir, 1, taskID)
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42, ExplorationID: 7}
	_, skips, err := writeTaskArchiveWithin(t, archivePath, stage.payload, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(stage.payload, "files", "tasks", taskID)
	renamed := filepath.Join(stage.payload, "files", "tasks", taskID+"-renamed")
	if err := os.Rename(staged, renamed); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(renamed, "a.fifo")
	if err := os.Remove(fifo); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fifo, []byte("replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stage.sealSkips(skips); !errors.Is(err, errTaskArchiveTypeChanged) {
		t.Fatalf("seal error = %v, want the skipped FIFO replaced by a file", err)
	}
	if err := stage.rollback(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(taskDir, "a.fifo"))
	if err != nil || string(got) != "replaced" {
		t.Fatalf("restored replacement = %q, %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(taskDir, "keep.txt"))
	if err != nil || string(got) != "keep" {
		t.Fatalf("restored keep.txt = %q, %v", got, err)
	}
	if _, err := os.Lstat(stage.root); !os.IsNotExist(err) {
		t.Fatalf("stage after rollback err=%v", err)
	}
}

func TestTaskArchiveSkipMissingParentIsNotUnchanged(t *testing.T) {
	payload := t.TempDir()
	dir := filepath.Join(payload, "dir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "a.fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	_, skips, err := writeTaskArchiveWithin(t, archive, payload, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "dir")
	if err := os.Rename(dir, outside); err != nil {
		t.Fatal(err)
	}
	if err := verifyArchiveSkipJournal(payload, skips); !errors.Is(err, errTaskArchiveSkipUnverified) {
		t.Fatalf("verify with the parent outside the stage = %v", err)
	}
}

// TestTaskArchiveCommitRemovesVerifiedStage seals a skipped FIFO, then
// replaces it. Commit still deletes the stage. The journal does not cover a
// change made after the check succeeds.
func TestTaskArchiveCommitRemovesVerifiedStage(t *testing.T) {
	dataDir := t.TempDir()
	taskID := "42"
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(taskDir, "a.fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage, err := stageTaskArchiveFiles(dataDir, 1, taskID, 7)
	if err != nil {
		t.Fatal(err)
	}
	archivePath := taskArchivePath(dataDir, 1, taskID)
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42, ExplorationID: 7}
	_, skips, err := writeTaskArchiveWithin(t, archivePath, stage.payload, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := stage.sealSkips(skips); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(stage.payload, "files", "tasks", taskID, "a.fifo")
	if err := os.Remove(staged); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("after-seal"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stage.commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stage.root); !os.IsNotExist(err) {
		t.Fatalf("verified stage still present: %v", err)
	}
	if _, err := os.Lstat(staged); !os.IsNotExist(err) {
		t.Fatalf("replacement survived commit: %v", err)
	}
}
