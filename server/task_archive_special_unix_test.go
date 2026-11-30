//go:build unix

package server

import (
	"net"
	"os"
	"path/filepath"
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

// TestTaskArchiveSkipsFIFOSwappedAfterListing replaces a file after the walk
// has classified it as regular. Opening that path must not block, and the FIFO
// must not be stored.
func TestTaskArchiveSkipsFIFOSwappedAfterListing(t *testing.T) {
	payload := t.TempDir()
	if err := os.MkdirAll(filepath.Join(payload, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"0-early.txt":     "early",
		"a-victim.txt":    "replace me",
		"b-keep.txt":      "keep",
		"nested/note.txt": "note",
	} {
		if err := os.WriteFile(filepath.Join(payload, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { taskArchiveBeforeOpen = nil })
	taskArchiveBeforeOpen = func(path string) {
		if filepath.Base(path) != "a-victim.txt" {
			return
		}
		st, err := os.Lstat(path)
		if err != nil {
			t.Fatalf("lstat before swap: %v", err)
		}
		if !st.Mode().IsRegular() {
			t.Fatalf("listed file is %v, want a regular file", st.Mode())
		}
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove listed file: %v", err)
		}
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
	}

	archivePath := filepath.Join(t.TempDir(), "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	_, _, checksum, err := writeTaskArchivePackage(archivePath, payload, snapshot)
	if err != nil {
		t.Fatalf("archive blocked or failed after a listed file became a FIFO: %v", err)
	}
	extracted := filepath.Join(t.TempDir(), "restore")
	if err := extractTaskArchivePackage(archivePath, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"0-early.txt":     "early",
		"b-keep.txt":      "keep",
		"nested/note.txt": "note",
	} {
		got, err := os.ReadFile(filepath.Join(extracted, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Fatalf("restored %s = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(extracted, "a-victim.txt")); !os.IsNotExist(err) {
		t.Fatalf("FIFO swapped in after listing was archived: %v", err)
	}
}
