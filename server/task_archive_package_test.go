package server

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	pgdb "github.com/Autumn-27/artex/db"
	"github.com/klauspost/compress/zstd"
)

// writeTaskArchiveWithin fails the test if packaging is still running after
// 5s. A FIFO swapped in for a listed file must not block the archive worker
// until the package timeout.
func writeTaskArchiveWithin(t *testing.T, archivePath, payload string, snapshot *pgdb.TaskArchiveSnapshot) (string, *archiveSkipJournal, error) {
	t.Helper()
	type result struct {
		checksum string
		skips    *archiveSkipJournal
		err      error
	}
	done := make(chan result, 1)
	go func() {
		_, _, checksum, skips, err := writeTaskArchivePackage(archivePath, payload, snapshot)
		done <- result{checksum, skips, err}
	}()
	select {
	case res := <-done:
		return res.checksum, res.skips, res.err
	case <-time.After(5 * time.Second):
		t.Fatal("archive still running after 5s")
	}
	return "", nil, nil
}

func TestTaskArchivePackageFilesRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	taskID := "42"
	explorationID := int64(73)
	taskFile := filepath.Join(dataDir, "tasks", taskID, "uploads", "evidence.txt")
	transcriptFile := filepath.Join(dataDir, "transcripts", "exp73-worker-1.jsonl")
	unrelatedTranscript := filepath.Join(dataDir, "transcripts", "exp74-worker-1.jsonl")
	for path, body := range map[string]string{
		taskFile:            "task evidence",
		transcriptFile:      "transcript",
		unrelatedTranscript: "leave me hot",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	stage, err := stageTaskArchiveFiles(dataDir, 1, taskID, explorationID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(taskFile); !os.IsNotExist(err) {
		t.Fatalf("task file still hot after staging: %v", err)
	}
	if _, err := os.Stat(transcriptFile); !os.IsNotExist(err) {
		t.Fatalf("task transcript still hot after staging: %v", err)
	}
	if _, err := os.Stat(unrelatedTranscript); err != nil {
		t.Fatalf("unrelated transcript was staged: %v", err)
	}

	archivePath := taskArchivePath(dataDir, 1, taskID)
	streamPath := filepath.Join(stage.payload, filepath.FromSlash(pgdb.TaskArchiveLLMRecordsPath))
	if err := os.MkdirAll(filepath.Dir(streamPath), archiveDirMode); err != nil {
		t.Fatal(err)
	}
	streamBody := []byte("{\"id\":1,\"raw_request\":\"large\"}\n")
	if err := os.WriteFile(streamPath, streamBody, archiveFileMode); err != nil {
		t.Fatal(err)
	}
	snapshot := &pgdb.TaskArchiveSnapshot{
		FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42, ExplorationID: explorationID,
		StreamedTables: map[string]string{"llm_records": pgdb.TaskArchiveLLMRecordsPath},
	}
	original, compressed, checksum, skips, err := writeTaskArchivePackage(archivePath, stage.payload, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if original == 0 || compressed == 0 || checksum == "" {
		t.Fatalf("invalid package metrics original=%d compressed=%d checksum=%q", original, compressed, checksum)
	}
	if err := stage.sealSkips(skips); err != nil {
		t.Fatal(err)
	}
	if err := stage.commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stage.root); !os.IsNotExist(err) {
		t.Fatalf("verified empty stage still present: %v", err)
	}
	extracted := filepath.Join(dataDir, "restore")
	if err := extractTaskArchivePackage(archivePath, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(extracted, filepath.FromSlash(pgdb.TaskArchiveLLMRecordsPath))); err != nil || !bytes.Equal(got, streamBody) {
		t.Fatalf("streamed LLM archive payload=%q err=%v", got, err)
	}
	installed, err := installTaskArchiveFiles(dataDir, extracted, taskID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := installed.commit(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{taskFile: "task evidence", transcriptFile: "transcript"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("restored %s = %q, %v; want %q", path, got, err, want)
		}
	}
	if err := extractTaskArchivePackage(archivePath, "deadbeef", filepath.Join(dataDir, "bad-checksum")); err == nil {
		t.Fatal("checksum mismatch was accepted")
	}
}

func TestTaskArchivePackageSkipsSymlink(t *testing.T) {
	dataDir := t.TempDir()
	payload := filepath.Join(dataDir, "payload")
	if err := os.MkdirAll(payload, archiveDirMode); err != nil {
		t.Fatal(err)
	}
	regular := filepath.Join(payload, "keep.txt")
	if err := os.WriteFile(regular, []byte("keep me"), archiveFileMode); err != nil {
		t.Fatal(err)
	}
	// 工作目录里出现的符号链接应被跳过，而不是让整个归档失败。
	if err := os.Symlink(regular, filepath.Join(payload, "link.txt")); err != nil {
		t.Skipf("symlink unsupported on this platform: %v", err)
	}

	archivePath := filepath.Join(dataDir, "archive.tar.zst")
	snapshot := &pgdb.TaskArchiveSnapshot{FormatVersion: pgdb.TaskArchiveFormatVersion, TaskID: 42}
	_, _, checksum, _, err := writeTaskArchivePackage(archivePath, payload, snapshot)
	if err != nil {
		t.Fatalf("archive should skip symlink, not fail: %v", err)
	}
	extracted := filepath.Join(dataDir, "restore")
	if err := extractTaskArchivePackage(archivePath, checksum, extracted); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(extracted, "keep.txt")); err != nil || string(got) != "keep me" {
		t.Fatalf("regular file not archived: got=%q err=%v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(extracted, "link.txt")); !os.IsNotExist(err) {
		t.Fatalf("symlink should have been skipped, but link.txt exists: %v", err)
	}
}

func TestTaskArchiveStageJournalRollsBackInterruptedMoves(t *testing.T) {
	dataDir := t.TempDir()
	taskFile := filepath.Join(dataDir, "tasks", "42", "evidence.txt")
	transcriptFile := filepath.Join(dataDir, "transcripts", "exp73-worker.jsonl")
	for _, path := range []string{taskFile, transcriptFile} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(path), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stage, err := stageTaskArchiveFiles(dataDir, 9, "42", 73)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(stage.root, "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var journal archiveStageJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		t.Fatal(err)
	}
	if len(journal.Moves) != 2 {
		t.Fatalf("journal moves=%d, want 2", len(journal.Moves))
	}
	for _, move := range journal.Moves {
		if !move.HasID || move.Ino == 0 {
			t.Fatalf("move %+v has no file identity", move)
		}
	}
	recovered := &taskArchiveFileStage{root: stage.root, payload: stage.payload, journal: journal}
	if err := recovered.rollback(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{taskFile, transcriptFile} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("interrupted archive did not restore %s: %v", path, err)
		}
	}
}

func TestTaskArchiveRollbackFindsRenamedRoot(t *testing.T) {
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
	staged := filepath.Join(stage.payload, "files", "tasks", "42")
	renamed := filepath.Join(stage.payload, "renamed-task")
	if err := os.Rename(staged, renamed); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(renamed, "evidence.txt"), []byte("replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := stage.rollback(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(taskFile)
	if err != nil || string(got) != "replaced" {
		t.Fatalf("restored evidence = %q, %v", got, err)
	}
	if _, err := os.Lstat(stage.root); !os.IsNotExist(err) {
		t.Fatalf("stage after rollback err=%v", err)
	}
}

func TestTaskArchiveRollbackKeepsStageWhenRootIsGone(t *testing.T) {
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
	staged := filepath.Join(stage.payload, "files", "tasks", "42")
	outside := filepath.Join(t.TempDir(), "42")
	if err := os.Rename(staged, outside); err != nil {
		t.Fatal(err)
	}
	err = stage.rollback()
	if err == nil {
		t.Fatal("missing moved root was treated as success")
	}
	if _, statErr := os.Lstat(stage.root); statErr != nil {
		t.Fatalf("stage was removed after an unaccounted move: %v", statErr)
	}
	got, readErr := os.ReadFile(filepath.Join(outside, "evidence.txt"))
	if readErr != nil || string(got) != "evidence" {
		t.Fatalf("root outside the stage = %q, %v", got, readErr)
	}
	if _, statErr := os.Lstat(taskFile); !os.IsNotExist(statErr) {
		t.Fatalf("original workspace reappeared: %v", statErr)
	}
}

func TestTaskArchiveResumeRestoresRenamedRoot(t *testing.T) {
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
	staged := filepath.Join(stage.payload, "files", "tasks", "42")
	if err := os.Rename(staged, filepath.Join(stage.payload, "renamed-task")); err != nil {
		t.Fatal(err)
	}
	resumed, err := stageTaskArchiveFiles(dataDir, 9, "42", 73)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(resumed.payload, "files", "tasks", "42", "evidence.txt"))
	if err != nil || string(got) != "evidence" {
		t.Fatalf("restaged evidence = %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(resumed.payload, "renamed-task")); !os.IsNotExist(err) {
		t.Fatalf("renamed root survived resume: %v", err)
	}
	if _, err := os.Lstat(taskFile); !os.IsNotExist(err) {
		t.Fatalf("source still present after restaging: %v", err)
	}
}

func TestTaskArchiveResumeKeepsStageWhenRootIsGone(t *testing.T) {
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
	outside := filepath.Join(t.TempDir(), "42")
	if err := os.Rename(filepath.Join(stage.payload, "files", "tasks", "42"), outside); err != nil {
		t.Fatal(err)
	}
	if _, err := stageTaskArchiveFiles(dataDir, 9, "42", 73); err == nil {
		t.Fatal("resume packaged a stage whose moved root is gone")
	}
	if _, err := os.Lstat(stage.root); err != nil {
		t.Fatalf("stage was removed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(outside, "evidence.txt"))
	if err != nil || string(got) != "evidence" {
		t.Fatalf("root outside the stage = %q, %v", got, err)
	}
}

func TestRecoverUncommittedArchiveRollsBack(t *testing.T) {
	dataDir := t.TempDir()
	taskFile := filepath.Join(dataDir, "tasks", "42", "evidence.txt")
	if err := os.MkdirAll(filepath.Dir(taskFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(taskFile, []byte("evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := stageTaskArchiveFiles(dataDir, 9, "42", 73); err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(dataDir, "partial.tar.zst")
	if err := os.WriteFile(partial, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup := archiveLookupFunc(func(int64) (*pgdb.TaskArchive, error) {
		return &pgdb.TaskArchive{State: pgdb.ArchiveFailed, ArchivePath: partial}, nil
	})
	if err := recoverTaskArchiveStages(dataDir, lookup); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(taskFile); err != nil {
		t.Fatalf("uncommitted archive did not restore the workspace: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(taskArchiveRoot(dataDir), ".staging", "9")); !os.IsNotExist(err) {
		t.Fatalf("rolled-back stage err=%v", err)
	}
	if _, err := os.Lstat(partial); !os.IsNotExist(err) {
		t.Fatalf("partial package err=%v", err)
	}
}

func TestTaskArchiveRestoreJournalRollsBackInterruptedInstall(t *testing.T) {
	dataDir := t.TempDir()
	extracted := filepath.Join(dataDir, "archives", "tasks", ".restore", "11-test")
	source := filepath.Join(extracted, "files", "tasks", "42", "evidence.txt")
	if err := os.MkdirAll(filepath.Dir(source), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := installTaskArchiveFiles(dataDir, extracted, "42", 11)
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(dataDir, "tasks", "42", "evidence.txt")
	if _, err := os.Stat(destination); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(extracted, "restore-journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var journal archiveRestoreJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		t.Fatal(err)
	}
	if journal.ArchiveID != 11 || len(journal.Moves) != 1 {
		t.Fatalf("unexpected restore journal: %+v", journal)
	}
	recovered := &taskArchiveRestoreFiles{extracted: extracted, moves: journal.Moves}
	if err := recovered.rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("hot destination remains after restore rollback: %v", err)
	}
	if got, err := os.ReadFile(source); err != nil || string(got) != "evidence" {
		t.Fatalf("restore source=%q err=%v", got, err)
	}
}

func TestTaskArchiveDeletePackageCanResumeFromStagedPath(t *testing.T) {
	dataDir := t.TempDir()
	archivePath := taskArchivePath(dataDir, 21, "42")
	if err := os.MkdirAll(filepath.Dir(archivePath), archiveDirMode); err != nil {
		t.Fatal(err)
	}
	staged := archivePath + ".deleting-21"
	if err := os.WriteFile(staged, []byte("archive"), archiveFileMode); err != nil {
		t.Fatal(err)
	}
	got, moved, err := stageTaskArchivePackageDelete(archivePath, 21)
	if err != nil || !moved || got != staged {
		t.Fatalf("resume staged package path=%q moved=%v err=%v", got, moved, err)
	}
}

func TestTaskArchivePackageRejectsTraversal(t *testing.T) {
	var compressed bytes.Buffer
	encoder, err := zstd.NewWriter(&compressed)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(encoder)
	content := []byte("escape")
	if err := tw.WriteHeader(&tar.Header{Name: "../escape.txt", Mode: 0o600, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "malicious.tar.zst")
	if err := os.WriteFile(path, compressed.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := extractTaskArchivePackage(path, "", root); err == nil {
		t.Fatal("path traversal archive was accepted")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("traversal wrote outside destination: %v", err)
	}
}

// TestTaskArchiveFailsWhenListedFileBecomesDirectory replaces a listed regular
// file with a directory before it is opened. The archive must fail. Committing
// the stage would delete that directory, so the failure path rolls it back and
// the directory's contents must still be readable.
func TestTaskArchiveFailsWhenListedFileBecomesDirectory(t *testing.T) {
	dataDir := t.TempDir()
	taskID := "42"
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(taskDir, "a-victim.txt")
	keep := filepath.Join(taskDir, "keep.txt")
	if err := os.WriteFile(victim, []byte("replace me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage, err := stageTaskArchiveFiles(dataDir, 1, taskID, 7)
	if err != nil {
		t.Fatal(err)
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
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Errorf("replace file with directory: %v", err)
			return
		}
		if err := os.WriteFile(filepath.Join(path, "secret.txt"), []byte("kept"), 0o600); err != nil {
			t.Errorf("write directory contents: %v", err)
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
	if !errors.Is(err, errTaskArchiveReplacedByDirectory) {
		t.Errorf("archive error = %v, want a listed file replaced by a directory", err)
	}
	got, readErr := os.ReadFile(filepath.Join(victim, "secret.txt"))
	if readErr != nil || string(got) != "kept" {
		t.Errorf("directory contents after the failed archive = %q, %v", got, readErr)
	}
	got, readErr = os.ReadFile(keep)
	if readErr != nil || string(got) != "keep" {
		t.Errorf("restored %s = %q, %v", keep, got, readErr)
	}
}

// openFDCount reports process file descriptors on Linux, or -1 where that
// count is not available. Callers use it to catch a descriptor leak.
func openFDCount() int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(entries)
}

type readyArchiveLookup struct{}

func (readyArchiveLookup) GetTaskArchive(int64) (*pgdb.TaskArchive, error) {
	return &pgdb.TaskArchive{State: pgdb.ArchiveReady}, nil
}

type archiveLookupFunc func(id int64) (*pgdb.TaskArchive, error)

func (f archiveLookupFunc) GetTaskArchive(id int64) (*pgdb.TaskArchive, error) {
	return f(id)
}

func TestRecoverCommittedArchiveStageIsRemoved(t *testing.T) {
	cases := []struct {
		name    string
		archive *pgdb.TaskArchive
		skips   *archiveSkipJournal
	}{
		{name: "ready-missing-skips", archive: &pgdb.TaskArchive{State: pgdb.ArchiveReady}},
		{name: "ready-unverified", archive: &pgdb.TaskArchive{State: pgdb.ArchiveReady}, skips: &archiveSkipJournal{Entries: []archiveSkipRecord{{Name: "a.fifo"}}}},
		{name: "ready-verified-skipped", archive: &pgdb.TaskArchive{State: pgdb.ArchiveReady}, skips: &archiveSkipJournal{Verified: true, Entries: []archiveSkipRecord{{Name: "a.fifo", Kind: 1}}}},
		{name: "ready-verified-empty", archive: &pgdb.TaskArchive{State: pgdb.ArchiveReady}, skips: &archiveSkipJournal{Verified: true}},
		{name: "restore-queued", archive: &pgdb.TaskArchive{State: pgdb.RestoreQueued, ArchivePath: "package-path"}},
		{name: "row-gone", archive: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "7")
			staged := filepath.Join(root, "payload", "files", "tasks", "42", "only-copy.txt")
			if err := os.MkdirAll(filepath.Dir(staged), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(staged, []byte("staged"), 0o600); err != nil {
				t.Fatal(err)
			}
			hot := filepath.Join(dataDir, "tasks", "42", "only-copy.txt")
			if err := os.MkdirAll(filepath.Dir(hot), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(hot, []byte("restored"), 0o600); err != nil {
				t.Fatal(err)
			}
			packagePath := filepath.Join(dataDir, "package.tar.zst")
			if err := os.WriteFile(packagePath, []byte("package"), 0o600); err != nil {
				t.Fatal(err)
			}
			archive := tc.archive
			if archive != nil && archive.ArchivePath == "package-path" {
				copied := *archive
				copied.ArchivePath = packagePath
				archive = &copied
			}
			journal := archiveStageJournal{
				ArchiveID: 7,
				TaskID:    "42",
				Moves: []archiveFileMove{{
					Source: hot, Relative: filepath.Join("files", "tasks", "42"), HasID: true, Dev: 1, Ino: 1,
				}},
				Skips: tc.skips,
			}
			if err := writeArchiveJournal(filepath.Join(root, "journal.json"), journal); err != nil {
				t.Fatal(err)
			}
			lookup := archiveLookupFunc(func(int64) (*pgdb.TaskArchive, error) { return archive, nil })
			if err := recoverTaskArchiveStages(dataDir, lookup); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(root); !os.IsNotExist(err) {
				t.Fatalf("committed stage err=%v", err)
			}
			got, err := os.ReadFile(hot)
			if err != nil || string(got) != "restored" {
				t.Fatalf("workspace after recovery = %q, %v", got, err)
			}
			if _, err := os.Lstat(packagePath); err != nil {
				t.Fatalf("package after recovery: %v", err)
			}
		})
	}

	t.Run("corrupt journal", func(t *testing.T) {
		dataDir := t.TempDir()
		root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "8")
		kept := filepath.Join(root, "payload", "only-copy.txt")
		if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(kept, []byte("only"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "journal.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := recoverTaskArchiveStages(dataDir, readyArchiveLookup{}); err == nil {
			t.Fatal("corrupt journal was ignored")
		}
		if _, err := os.Lstat(kept); err != nil {
			t.Fatalf("corrupt journal stage was removed: %v", err)
		}
	})

	t.Run("no journal", func(t *testing.T) {
		dataDir := t.TempDir()
		root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "9")
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := recoverTaskArchiveStages(dataDir, readyArchiveLookup{}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(root); !os.IsNotExist(err) {
			t.Fatalf("journal-less stage err=%v", err)
		}
	})
}
