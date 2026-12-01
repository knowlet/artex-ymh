package server

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	pgdb "github.com/Autumn-27/artex/db"
	"github.com/klauspost/compress/zstd"
)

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
	original, compressed, checksum, err := writeTaskArchivePackage(archivePath, stage.payload, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if original == 0 || compressed == 0 || checksum == "" {
		t.Fatalf("invalid package metrics original=%d compressed=%d checksum=%q", original, compressed, checksum)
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
	_, _, checksum, err := writeTaskArchivePackage(archivePath, payload, snapshot)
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
	// Leave only the first recorded rename applied. The second root stays at its source.
	pending := journal.Moves[1]
	if err := os.Rename(filepath.Join(stage.payload, pending.Relative), pending.Source); err != nil {
		t.Fatal(err)
	}
	recovered := &taskArchiveFileStage{root: stage.root, payload: stage.payload, journal: journal}
	if err := cleanupUncommittedArchive(dataDir, recovered); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{taskFile, transcriptFile} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("interrupted archive did not restore %s: %v", path, err)
		}
	}
}

func TestTaskArchiveRollbackRestoresNestedRootFirst(t *testing.T) {
	dataDir := t.TempDir()
	outerSrc := filepath.Join(dataDir, "tasks", "42")
	innerSrc := filepath.Join(dataDir, "transcripts", "exp73-detail")
	root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "9")
	payload := filepath.Join(root, "payload")
	outerStaged := filepath.Join(payload, "files", "tasks", "42")
	innerStaged := filepath.Join(outerStaged, "nested")
	if err := os.MkdirAll(innerStaged, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outerStaged, "evidence.txt"), []byte("outer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(innerStaged, "note.txt"), []byte("inner"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The inner root is recorded first. Restoring the journal in reverse
	// would move the outer directory first and carry the inner root with it.
	stage := &taskArchiveFileStage{
		root: root, payload: payload,
		journal: archiveStageJournal{
			ArchiveID: 9, TaskID: "42",
			Moves: []archiveFileMove{
				{Source: innerSrc, Relative: filepath.Join("files", "tasks", "42", "nested")},
				{Source: outerSrc, Relative: filepath.Join("files", "tasks", "42")},
			},
		},
	}
	if err := cleanupUncommittedArchive(dataDir, stage); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(innerSrc, "note.txt")); err != nil || string(got) != "inner" {
		t.Fatalf("inner root = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(outerSrc, "evidence.txt")); err != nil || string(got) != "outer" {
		t.Fatalf("outer root = %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(outerSrc, "nested")); !os.IsNotExist(err) {
		t.Fatalf("inner root was carried out with its parent: %v", err)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("stage after rollback err=%v", err)
	}
}

func TestTaskArchiveStageResumesRecordedMoves(t *testing.T) {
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
	resumed, err := stageTaskArchiveFiles(dataDir, 9, "42", 73)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(resumed.payload, "files", "tasks", "42", "evidence.txt"))
	if err != nil || string(got) != "evidence" {
		t.Fatalf("restaged evidence = %q, %v", got, err)
	}
	if _, err := os.Lstat(taskFile); !os.IsNotExist(err) {
		t.Fatalf("source still present after restaging: %v", err)
	}
}

func TestRecoverUncommittedArchiveRemovesDerivedPackage(t *testing.T) {
	// ArchivePath is empty until the row is marked ready. A crash during
	// compression leaves the .partial file. A crash after that file is renamed
	// into place and before the database commit leaves the final package.
	for _, tc := range []struct {
		name   string
		suffix string
	}{
		{name: "during compression", suffix: ".partial"},
		{name: "before commit", suffix: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			derived := taskArchivePath(dataDir, 9, "42")
			leftover := derived + tc.suffix
			if err := os.MkdirAll(filepath.Dir(leftover), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(leftover, []byte("package"), 0o600); err != nil {
				t.Fatal(err)
			}
			lookup := archiveLookupFunc(func(int64) (*pgdb.TaskArchive, error) {
				return &pgdb.TaskArchive{State: pgdb.ArchiveFailed}, nil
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
			for _, name := range []string{derived, derived + ".partial"} {
				if _, err := os.Lstat(name); !os.IsNotExist(err) {
					t.Fatalf("package %s err=%v", name, err)
				}
			}
		})
	}
}

func TestRecoverUncommittedArchiveKeepsJournalWhenPackageRemains(t *testing.T) {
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
	derived := taskArchivePath(dataDir, 9, "42")
	partial := derived + ".partial"
	if err := os.MkdirAll(filepath.Dir(derived), 0o700); err != nil {
		t.Fatal(err)
	}
	// os.Remove of a non-empty directory fails. That is the transient unlink
	// failure: the package is still on disk, so the journal has to stay.
	if err := os.MkdirAll(filepath.Join(derived, "blocked"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partial, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup := archiveLookupFunc(func(int64) (*pgdb.TaskArchive, error) {
		return &pgdb.TaskArchive{State: pgdb.ArchiveFailed}, nil
	})
	if err := recoverTaskArchiveStages(dataDir, lookup); err == nil {
		t.Fatal("package removal failure was ignored")
	}
	if _, err := os.Lstat(taskFile); err != nil {
		t.Fatalf("workspace was not restored: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(stage.root, "journal.json")); err != nil {
		t.Fatalf("journal was deleted while the package remained: %v", err)
	}
	if _, err := os.Lstat(derived); err != nil {
		t.Fatalf("blocked package err=%v", err)
	}
	if _, err := os.Lstat(partial); !os.IsNotExist(err) {
		t.Fatalf("partial package err=%v", err)
	}

	if err := os.RemoveAll(derived); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(derived, []byte("package"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverTaskArchiveStages(dataDir, lookup); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(stage.root, "journal.json")); !os.IsNotExist(err) {
		t.Fatalf("journal after the package was removed: %v", err)
	}
	if _, err := os.Lstat(derived); !os.IsNotExist(err) {
		t.Fatalf("package after the second recovery: %v", err)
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
	}{
		{name: "ready", archive: &pgdb.TaskArchive{State: pgdb.ArchiveReady}},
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
			packagePath := taskArchivePath(dataDir, 7, "42")
			if err := os.MkdirAll(filepath.Dir(packagePath), 0o700); err != nil {
				t.Fatal(err)
			}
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
				Version:   archiveJournalVersion,
				ArchiveID: 7,
				TaskID:    "42",
				Moves: []archiveFileMove{{
					Source: hot, Relative: filepath.Join("files", "tasks", "42"),
				}},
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

	t.Run("empty journal", func(t *testing.T) {
		dataDir := t.TempDir()
		root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "8")
		kept := filepath.Join(root, "payload", "only-copy.txt")
		if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(kept, []byte("only"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "journal.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := recoverTaskArchiveStages(dataDir, readyArchiveLookup{}); err == nil {
			t.Fatal("empty journal was treated as a finished archive")
		}
		if _, err := os.Lstat(kept); err != nil {
			t.Fatalf("empty journal stage was removed: %v", err)
		}
	})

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

func TestRejectNonUTF8ArchivePaths(t *testing.T) {
	bad := string([]byte{0xff})
	err := rejectNonUTF8ArchivePaths("42", []archiveFileMove{{
		Source:   filepath.Join("transcripts", "exp73-"+bad+".jsonl"),
		Relative: filepath.Join("files", "transcripts", "exp73-"+bad+".jsonl"),
	}})
	if err == nil || !strings.Contains(err.Error(), "not valid UTF-8") {
		t.Fatalf("recorded path error = %v", err)
	}
	if err := rejectNonUTF8ArchivePaths(bad, nil); err == nil {
		t.Fatal("invalid task id was accepted")
	}
	if err := rejectNonUTF8ArchivePaths("42", []archiveFileMove{{
		Source: filepath.Join("tasks", "42"), Relative: filepath.Join("files", "tasks", "42"),
	}}); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverLiteralReplacementSkipsUnappliedMove(t *testing.T) {
	dataDir := t.TempDir()
	name := "exp73-" + string(utf8.RuneError) + ".jsonl"
	transcript := filepath.Join(dataDir, "transcripts", name)
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "9")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	journal := archiveStageJournal{
		Version:   archiveJournalVersion,
		ArchiveID: 9,
		TaskID:    "42",
		Moves: []archiveFileMove{{
			Source:   transcript,
			Relative: filepath.Join("files", "transcripts", name),
		}},
	}
	if err := writeArchiveJournal(filepath.Join(root, "journal.json"), journal); err != nil {
		t.Fatal(err)
	}
	lookup := archiveLookupFunc(func(int64) (*pgdb.TaskArchive, error) {
		return &pgdb.TaskArchive{State: pgdb.ArchiveFailed}, nil
	})
	if err := recoverTaskArchiveStages(dataDir, lookup); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(transcript)
	if err != nil || string(got) != "kept" {
		t.Fatalf("transcript = %q, %v", got, err)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatalf("stage after recovery err=%v", err)
	}
}

func writeUnversionedJournal(t *testing.T, path string, archiveID int64, taskID string, moves []archiveFileMove) {
	t.Helper()
	body := struct {
		ArchiveID int64             `json:"archive_id"`
		TaskID    string            `json:"task_id"`
		Moves     []archiveFileMove `json:"moves"`
	}{archiveID, taskID, moves}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUnversionedASCIIJournalRecovers(t *testing.T) {
	t.Run("interrupted", func(t *testing.T) {
		dataDir := t.TempDir()
		source := filepath.Join(dataDir, "tasks", "42")
		root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "9")
		staged := filepath.Join(root, "payload", "files", "tasks", "42", "evidence.txt")
		if err := os.MkdirAll(filepath.Dir(staged), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(staged, []byte("evidence"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeUnversionedJournal(t, filepath.Join(root, "journal.json"), 9, "42", []archiveFileMove{{
			Source: source, Relative: filepath.Join("files", "tasks", "42"),
		}})
		lookup := archiveLookupFunc(func(int64) (*pgdb.TaskArchive, error) {
			return &pgdb.TaskArchive{State: pgdb.ArchiveFailed}, nil
		})
		if err := recoverTaskArchiveStages(dataDir, lookup); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(source, "evidence.txt"))
		if err != nil || string(got) != "evidence" {
			t.Fatalf("workspace = %q, %v", got, err)
		}
		if _, err := os.Lstat(root); !os.IsNotExist(err) {
			t.Fatalf("stage after recovery err=%v", err)
		}
	})

	t.Run("retry", func(t *testing.T) {
		dataDir := t.TempDir()
		source := filepath.Join(dataDir, "tasks", "42")
		if err := os.MkdirAll(source, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, "evidence.txt"), []byte("evidence"), 0o600); err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "9")
		writeUnversionedJournal(t, filepath.Join(root, "journal.json"), 9, "42", []archiveFileMove{{
			Source: source, Relative: filepath.Join("files", "tasks", "42"),
		}})
		stage, err := stageTaskArchiveFiles(dataDir, 9, "42", 73)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(stage.payload, "files", "tasks", "42", "evidence.txt"))
		if err != nil || string(got) != "evidence" {
			t.Fatalf("resumed workspace = %q, %v", got, err)
		}
	})

	t.Run("deleted row", func(t *testing.T) {
		dataDir := t.TempDir()
		root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "9")
		kept := filepath.Join(root, "payload", "files", "tasks", "42", "evidence.txt")
		if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(kept, []byte("copy"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeUnversionedJournal(t, filepath.Join(root, "journal.json"), 9, "42", []archiveFileMove{{
			Source: filepath.Join(dataDir, "tasks", "42"), Relative: filepath.Join("files", "tasks", "42"),
		}})
		if err := recoverTaskArchiveStages(dataDir, archiveLookupFunc(func(int64) (*pgdb.TaskArchive, error) {
			return nil, nil
		})); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(root); !os.IsNotExist(err) {
			t.Fatalf("stage after the row was deleted err=%v", err)
		}
	})
}

func TestUnversionedReplacementJournalIsKept(t *testing.T) {
	dataDir := t.TempDir()
	root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "9")
	kept := filepath.Join(root, "payload", "files", "transcripts", "kept.jsonl")
	if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("only"), 0o600); err != nil {
		t.Fatal(err)
	}
	name := "exp73-" + string(utf8.RuneError) + ".jsonl"
	writeUnversionedJournal(t, filepath.Join(root, "journal.json"), 9, "42", []archiveFileMove{{
		Source:   filepath.Join(dataDir, "transcripts", name),
		Relative: filepath.Join("files", "transcripts", name),
	}})
	lookup := archiveLookupFunc(func(int64) (*pgdb.TaskArchive, error) {
		return &pgdb.TaskArchive{State: pgdb.ArchiveFailed}, nil
	})
	if err := recoverTaskArchiveStages(dataDir, lookup); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(kept); err != nil || string(got) != "only" {
		t.Fatalf("stage copy = %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "journal.json")); err != nil {
		t.Fatalf("journal was deleted: %v", err)
	}
}

func TestUnknownJournalVersionIsLeft(t *testing.T) {
	dataDir := t.TempDir()
	root := filepath.Join(taskArchiveRoot(dataDir), ".staging", "9")
	kept := filepath.Join(root, "payload", "only-copy.txt")
	if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("only"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"version":2,"archive_id":9,"moves":"not-an-array"}`)
	if err := os.WriteFile(filepath.Join(root, "journal.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverTaskArchiveStages(dataDir, readyArchiveLookup{}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(kept); err != nil || string(got) != "only" {
		t.Fatalf("stage copy = %q, %v", got, err)
	}
}
