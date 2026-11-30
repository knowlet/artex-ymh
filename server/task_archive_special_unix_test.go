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
	_, _, checksum, skips, err := writeTaskArchivePackage(archivePath, stage.payload, snapshot)
	if err != nil {
		t.Fatalf("the task could not be archived: %v", err)
	}
	if err := stage.sealSkips(skips); err != nil {
		t.Fatal(err)
	}
	if len(skips.Entries) == 0 {
		t.Fatal("special file was not recorded")
	}
	if err := stage.commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(stage.payload, "files", "tasks", taskID)); err != nil {
		t.Fatalf("stage with a skipped name was removed: %v", err)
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
			t.Errorf("lstat before swap: %v", err)
			return
		}
		if !st.Mode().IsRegular() {
			t.Errorf("listed file is %v, want a regular file", st.Mode())
			return
		}
		if err := os.Remove(path); err != nil {
			t.Errorf("remove listed file: %v", err)
			return
		}
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Errorf("mkfifo: %v", err)
		}
	}

	archivePath := filepath.Join(t.TempDir(), "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	checksum, _, err := writeTaskArchiveWithin(t, archivePath, payload, snapshot)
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

// TestTaskArchiveSkipsUnreadableFIFOSwappedAfterListing covers a mode-000 FIFO.
// Open returns EACCES before fstat, and that must be a skip rather than an
// archive failure.
func TestTaskArchiveSkipsUnreadableFIFOSwappedAfterListing(t *testing.T) {
	payload := t.TempDir()
	for name, body := range map[string]string{
		"a-victim.txt": "replace me",
		"b-keep.txt":   "keep",
	} {
		if err := os.WriteFile(filepath.Join(payload, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { taskArchiveBeforeOpen = nil })
	taskArchiveBeforeOpen = func(path string) {
		if filepath.Base(path) != "a-victim.txt" {
			return
		}
		if err := os.Remove(path); err != nil {
			t.Errorf("remove listed file: %v", err)
			return
		}
		if err := syscall.Mkfifo(path, 0); err != nil {
			t.Errorf("mkfifo: %v", err)
		}
	}

	archivePath := filepath.Join(t.TempDir(), "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	checksum, _, err := writeTaskArchiveWithin(t, archivePath, payload, snapshot)
	if err != nil {
		t.Fatalf("unreadable FIFO aborted the archive: %v", err)
	}
	extracted := filepath.Join(t.TempDir(), "restore")
	if err := extractTaskArchivePackage(archivePath, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(extracted, "b-keep.txt"))
	if err != nil || string(got) != "keep" {
		t.Fatalf("restored b-keep.txt = %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(extracted, "a-victim.txt")); !os.IsNotExist(err) {
		t.Fatalf("mode-000 FIFO was archived: %v", err)
	}
}

// TestTaskArchiveSkipsSymlinkSwappedAfterListing replaces a listed file with a
// symlink. The archive must not store the target's bytes under that name.
func TestTaskArchiveSkipsSymlinkSwappedAfterListing(t *testing.T) {
	root := t.TempDir()
	payload := filepath.Join(root, "payload")
	if err := os.MkdirAll(payload, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payload, "a-victim.txt"), []byte("replace me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payload, "b-keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { taskArchiveBeforeOpen = nil })
	taskArchiveBeforeOpen = func(path string) {
		if filepath.Base(path) != "a-victim.txt" {
			return
		}
		if err := os.Remove(path); err != nil {
			t.Errorf("remove listed file: %v", err)
			return
		}
		if err := os.Symlink(outside, path); err != nil {
			t.Errorf("symlink: %v", err)
		}
	}

	archivePath := filepath.Join(root, "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	checksum, _, err := writeTaskArchiveWithin(t, archivePath, payload, snapshot)
	if err != nil {
		t.Fatalf("symlink swapped in after listing failed the archive: %v", err)
	}
	extracted := filepath.Join(root, "restore")
	if err := extractTaskArchivePackage(archivePath, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(extracted, "b-keep.txt"))
	if err != nil || string(got) != "keep" {
		t.Fatalf("restored b-keep.txt = %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(extracted, "a-victim.txt")); !os.IsNotExist(err) {
		t.Fatalf("symlink swapped in after listing was archived: %v", err)
	}
}

// TestTaskArchiveDoesNotFollowParentReplacedBySymlink replaces a parent
// directory with a symlink after that directory has been opened and its child
// listed. The child must be copied from the opened directory, not from the
// symlink target.
func TestTaskArchiveDoesNotFollowParentReplacedBySymlink(t *testing.T) {
	root := t.TempDir()
	payload := filepath.Join(root, "payload")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(filepath.Join(payload, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payload, "sub", "secret.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(payload, "b-keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { taskArchiveBeforeOpen = nil })
	taskArchiveBeforeOpen = func(path string) {
		if filepath.Base(path) != "secret.txt" {
			return
		}
		sub := filepath.Dir(path)
		if err := os.Rename(sub, sub+".orig"); err != nil {
			t.Errorf("rename parent: %v", err)
			return
		}
		if err := os.Symlink(outside, sub); err != nil {
			t.Errorf("replace parent with symlink: %v", err)
		}
	}

	archivePath := filepath.Join(root, "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	checksum, _, err := writeTaskArchiveWithin(t, archivePath, payload, snapshot)
	if err != nil {
		t.Fatalf("archive: %v", err)
	}
	extracted := filepath.Join(root, "restore")
	if err := extractTaskArchivePackage(archivePath, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(extracted, "sub", "secret.txt"))
	if err != nil || string(got) != "inside" {
		t.Fatalf("archived sub/secret.txt = %q, %v; want the file from the opened directory", got, err)
	}
	got, err = os.ReadFile(filepath.Join(extracted, "b-keep.txt"))
	if err != nil || string(got) != "keep" {
		t.Fatalf("restored b-keep.txt = %q, %v", got, err)
	}
	replaced, lerr := os.Lstat(filepath.Join(payload, "sub"))
	if lerr != nil || replaced.Mode()&os.ModeSymlink == 0 {
		mode := os.FileMode(0)
		if replaced != nil {
			mode = replaced.Mode()
		}
		t.Fatalf("parent directory was not replaced before the child was read: mode=%v err=%v", mode, lerr)
	}
}
