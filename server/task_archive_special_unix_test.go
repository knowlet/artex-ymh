//go:build unix

package server

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	pgdb "github.com/Autumn-27/artex/db"
)

// A named pipe or a socket left in the task workspace by a command must not
// make the archive unrestorable, nor stop the task from being archived.
// The cases are separate: a failure to bind a socket must not skip the FIFO.
func TestTaskArchiveSkipsSpecialFiles(t *testing.T) {
	t.Run("fifo", func(t *testing.T) {
		archiveSpecialRoundTrip(t, []string{"test.fifo"}, func(t *testing.T, runDir string) {
			if err := syscall.Mkfifo(filepath.Join(runDir, "test.fifo"), 0o600); err != nil {
				t.Skipf("mkfifo: %v", err)
			}
		})
	})
	t.Run("socket", func(t *testing.T) {
		archiveSpecialRoundTrip(t, []string{"ctl.sock"}, func(t *testing.T, runDir string) {
			// A unix socket path is limited to about 100 bytes. Bind a relative
			// name from the workspace so a long TempDir still fits.
			t.Chdir(runDir)
			ln, err := net.Listen("unix", "ctl.sock")
			if err != nil {
				t.Skipf("unix socket: %v", err)
			}
			ln.(*net.UnixListener).SetUnlinkOnClose(false)
			ln.Close()
		})
	})
}

func archiveSpecialRoundTrip(t *testing.T, absent []string, plant func(t *testing.T, runDir string)) {
	t.Helper()
	dataDir := t.TempDir()
	t.Chdir(dataDir)
	taskID := "42"
	runDir := filepath.Join(dataDir, "tasks", taskID, "main")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	evidence := filepath.Join(runDir, "evidence.txt")
	if err := os.WriteFile(evidence, []byte("task evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	plant(t, runDir)
	if t.Skipped() {
		return
	}

	stage, err := stageTaskArchiveFiles(dataDir, 1, taskID, 7)
	if err != nil {
		t.Fatal(err)
	}
	archivePath := taskArchivePath(dataDir, 1, taskID)
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42, ExplorationID: 7}
	_, _, checksum, err := writeTaskArchivePackage(archivePath, stage.payload, snapshot)
	if err != nil {
		t.Fatalf("the task could not be archived: %v", err)
	}
	if err := stage.commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stage.root); !os.IsNotExist(err) {
		t.Fatalf("committed stage still present: %v", err)
	}
	extracted := filepath.Join(dataDir, "restore")
	if err := extractTaskArchivePackage(archivePath, checksum, extracted); err != nil {
		t.Fatalf("the archive of the task cannot be restored: %v", err)
	}
	installed, err := installTaskArchiveFiles(dataDir, extracted, taskID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := installed.commit(); err != nil {
		t.Fatal(err)
	}
	for _, name := range absent {
		if _, err := os.Lstat(filepath.Join(runDir, name)); !os.IsNotExist(err) {
			t.Fatalf("unsupported entry %s was restored or could not be checked: %v", name, err)
		}
	}
	if got, err := os.ReadFile(evidence); err != nil || string(got) != "task evidence" {
		t.Fatalf("restored %s = %q, %v", evidence, got, err)
	}
}

func TestTaskArchiveStageModeIsPrivate(t *testing.T) {
	dataDir := t.TempDir()
	taskFile := filepath.Join(dataDir, "tasks", "42", "evidence.txt")
	if err := os.MkdirAll(filepath.Dir(taskFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(taskFile, []byte("evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage, err := stageTaskArchiveFiles(dataDir, 9, "42", 73)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{stage.root, filepath.Dir(stage.root)} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("%s mode %o, want 0700", path, info.Mode().Perm())
		}
	}
}

func TestTaskArchiveRefusesInvalidUTF8Path(t *testing.T) {
	dataDir := t.TempDir()
	taskFile := filepath.Join(dataDir, "tasks", "42", "evidence.txt")
	transcript := filepath.Join(dataDir, "transcripts", "exp73-"+string([]byte{0xff})+".jsonl")
	if err := os.MkdirAll(filepath.Dir(taskFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(taskFile, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("kept"), 0o600); err != nil {
		// APFS rejects a byte that is not valid UTF-8. The validator itself is
		// covered on every platform by TestRejectNonUTF8ArchivePaths.
		if errors.Is(err, syscall.EINVAL) {
			t.Skipf("filesystem rejects a non-UTF-8 name: %v", err)
		}
		t.Fatal(err)
	}
	_, err := stageTaskArchiveFiles(dataDir, 9, "42", 73)
	if err == nil || !strings.Contains(err.Error(), "not valid UTF-8") {
		t.Fatalf("stage error = %v", err)
	}
	for _, path := range []string{taskFile, transcript} {
		got, readErr := os.ReadFile(path)
		if readErr != nil || string(got) != "kept" {
			t.Fatalf("%s = %q, %v", path, got, readErr)
		}
	}
	staged := filepath.Join(taskArchiveRoot(dataDir), ".staging", "9", "payload", "files", "transcripts")
	if _, statErr := os.Lstat(staged); !os.IsNotExist(statErr) {
		t.Fatalf("invalid name was moved into the stage: %v", statErr)
	}
}
