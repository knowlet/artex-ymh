package server

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	pgdb "github.com/Autumn-27/artex/db"
	"github.com/klauspost/compress/zstd"
)

const (
	archiveDirMode  = 0o700
	archiveFileMode = 0o600
	maxArchiveFiles = 1_000_000
	maxArchiveBytes = int64(1 << 47) // 128 TiB safety ceiling for corrupt headers.
)

type archiveFileMove struct {
	Source   string `json:"source"`
	Relative string `json:"relative"`
	// Dev and Ino identify the moved root. On Unix they are the device and
	// inode. On Windows Dev is the volume serial and Ino is the file index.
	// HasID is false only where the platform cannot read an identity.
	Dev   uint64 `json:"dev,omitempty"`
	Ino   uint64 `json:"ino,omitempty"`
	HasID bool   `json:"has_id,omitempty"`
}

// archiveFileID is the identity stored on an archiveFileMove.
type archiveFileID struct {
	Dev uint64
	Ino uint64
}

// errArchiveIdentityUnsupported is returned where a platform cannot read a
// file identity. Rollback then refuses to treat a missing staged path as
// success, because it cannot search for the renamed root.
var errArchiveIdentityUnsupported = errors.New("task archive file identity is not available")

type archiveStageJournal struct {
	ArchiveID int64             `json:"archive_id"`
	TaskID    string            `json:"task_id"`
	Moves     []archiveFileMove `json:"moves"`
	// Skips records the names left out of the package. It is written before
	// the archive row is committed. The stage is not kept because of it: a
	// failed check rolls the workspace back, and a committed archive deletes
	// the stage.
	Skips *archiveSkipJournal `json:"skips,omitempty"`
}

type archiveRestoreJournal struct {
	ArchiveID int64                 `json:"archive_id"`
	TaskID    int64                 `json:"task_id"`
	Moves     []restoredArchivePath `json:"moves"`
}

type taskArchiveFileStage struct {
	root    string
	payload string
	journal archiveStageJournal
	done    bool
}

type restoredArchivePath struct {
	Source      string
	Destination string
}

type taskArchiveRestoreFiles struct {
	extracted string
	moves     []restoredArchivePath
	done      bool
}

// writeArchiveJournal publishes value by renaming a complete temporary file
// over path. The destination is never opened with O_TRUNC: a crash while the
// temporary file is being written leaves the previous journal readable.
func writeArchiveJournal(path string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	published := false
	defer func() {
		if !published {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	published = true
	return syncArchiveDir(dir)
}

func notedArchiveMove(source, relative string) (archiveFileMove, error) {
	move := archiveFileMove{Source: source, Relative: relative}
	id, err := captureArchiveFileID(source)
	if err != nil {
		if errors.Is(err, errArchiveIdentityUnsupported) {
			return move, nil
		}
		return archiveFileMove{}, err
	}
	move.Dev = id.Dev
	move.Ino = id.Ino
	move.HasID = true
	return move, nil
}

func taskArchiveRoot(dataDir string) string {
	return filepath.Join(dataDir, "archives", "tasks")
}

func taskArchivePath(dataDir string, archiveID int64, taskID string) string {
	return filepath.Join(taskArchiveRoot(dataDir), fmt.Sprintf("task-%s-%d.tar.zst", taskID, archiveID))
}

func stageTaskArchiveFiles(dataDir string, archiveID int64, taskID string, explorationID int64) (*taskArchiveFileStage, error) {
	root := filepath.Join(taskArchiveRoot(dataDir), ".staging", strconv.FormatInt(archiveID, 10))
	stage := &taskArchiveFileStage{root: root, payload: filepath.Join(root, "payload")}
	journalPath := filepath.Join(root, "journal.json")
	if raw, err := os.ReadFile(journalPath); err == nil {
		if err := json.Unmarshal(raw, &stage.journal); err != nil {
			return nil, fmt.Errorf("read task archive staging journal: %w", err)
		}
		// A previous attempt left this stage. Put every recorded root back
		// before staging again. Replaying the renames would treat a root
		// that was renamed inside the stage as already gone, and the next
		// commit would delete it. A root that cannot be found stays on disk
		// and this attempt fails.
		if err := stage.rollback(); err != nil {
			return nil, err
		}
		stage = &taskArchiveFileStage{root: root, payload: filepath.Join(root, "payload")}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(stage.payload, "files"), archiveDirMode); err != nil {
		return nil, err
	}
	stage.journal = archiveStageJournal{ArchiveID: archiveID, TaskID: taskID}
	targets := []archiveFileMove{}
	taskDir := filepath.Join(dataDir, "tasks", taskID)
	if _, err := os.Lstat(taskDir); err == nil {
		move, err := notedArchiveMove(taskDir, filepath.Join("files", "tasks", taskID))
		if err != nil {
			return nil, err
		}
		targets = append(targets, move)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	transcriptDir := filepath.Join(dataDir, "transcripts")
	entries, err := os.ReadDir(transcriptDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	prefix := fmt.Sprintf("exp%d-", explorationID)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || (!entry.IsDir() && !strings.HasSuffix(name, ".jsonl")) {
			continue
		}
		move, err := notedArchiveMove(filepath.Join(transcriptDir, name), filepath.Join("files", "transcripts", name))
		if err != nil {
			return nil, err
		}
		targets = append(targets, move)
	}
	// Persist the complete plan before the first rename. Recovery can therefore
	// roll back any prefix of the moves after an abrupt process termination.
	stage.journal.Moves = targets
	if err := writeArchiveJournal(journalPath, stage.journal); err != nil {
		_ = stage.rollback()
		return nil, err
	}
	if err := stage.applyMoves(); err != nil {
		_ = stage.rollback()
		return nil, err
	}
	return stage, nil
}

// applyMoves performs the renames recorded in the journal. Entries already sitting
// in the payload are skipped, so an interrupted staging round can be resumed in
// place without moving anything twice.
func (s *taskArchiveFileStage) applyMoves() error {
	for _, move := range s.journal.Moves {
		destination := filepath.Join(s.payload, move.Relative)
		if _, err := os.Lstat(destination); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		if _, err := os.Lstat(move.Source); err != nil {
			if os.IsNotExist(err) {
				// Neither side exists: the path was removed outside the archive flow
				// after the journal was written. Nothing can be staged for it.
				continue
			}
			return err
		}
		if err := os.MkdirAll(filepath.Dir(destination), archiveDirMode); err != nil {
			return err
		}
		if err := os.Rename(move.Source, destination); err != nil {
			return fmt.Errorf("stage task archive path %s: %w", move.Source, err)
		}
	}
	return nil
}

func (s *taskArchiveFileStage) rollback() error {
	if s == nil || s.done {
		return nil
	}
	var errs []error
	for i := len(s.journal.Moves) - 1; i >= 0; i-- {
		move := s.journal.Moves[i]
		staged, err := s.locateMove(move)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if staged == "" {
			accounted, accErr := moveAccountedAtSource(move)
			if accErr != nil {
				errs = append(errs, accErr)
			} else if !accounted {
				errs = append(errs, fmt.Errorf("archive rollback cannot find %s", move.Relative))
			}
			continue
		}
		if err := restoreMovedRoot(move, staged); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		if err := os.RemoveAll(s.root); err != nil {
			errs = append(errs, err)
		}
	}
	s.done = true
	return errors.Join(errs...)
}

// locateMove returns the staged path of move. A recorded identity that is not
// at the expected path is searched for under the stage. An empty path means
// the root is not in the stage; the caller must not treat that as success
// unless the original source still has the identity.
func (s *taskArchiveFileStage) locateMove(move archiveFileMove) (string, error) {
	staged := filepath.Join(s.payload, move.Relative)
	if !move.HasID {
		if _, err := os.Lstat(staged); err == nil {
			return staged, nil
		} else if os.IsNotExist(err) {
			return "", nil
		} else {
			return "", err
		}
	}
	id := archiveFileID{Dev: move.Dev, Ino: move.Ino}
	ok, err := archivePathHasID(staged, id)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if ok {
		return staged, nil
	}
	match, n, err := findArchiveFileID(s.root, id)
	if err != nil {
		return "", err
	}
	if n > 1 {
		return "", fmt.Errorf("archive rollback identity for %s is not unique", move.Relative)
	}
	if n == 1 {
		return match, nil
	}
	return "", nil
}

func moveAccountedAtSource(move archiveFileMove) (bool, error) {
	if move.HasID {
		ok, err := archivePathHasID(move.Source, archiveFileID{Dev: move.Dev, Ino: move.Ino})
		if os.IsNotExist(err) {
			return false, nil
		}
		return ok, err
	}
	// No identity was recorded. A source that is still present means the
	// rename never happened. A source that is also absent cannot be told
	// from a root renamed inside the stage, so it is not accounted for.
	if _, err := os.Lstat(move.Source); err == nil {
		return true, nil
	} else if os.IsNotExist(err) {
		return false, nil
	} else {
		return false, err
	}
}

func restoreMovedRoot(move archiveFileMove, staged string) error {
	if move.HasID {
		ok, err := archivePathHasID(move.Source, archiveFileID{Dev: move.Dev, Ino: move.Ino})
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if ok {
			return nil
		}
	}
	if _, err := os.Lstat(move.Source); err == nil {
		return fmt.Errorf("archive rollback destination exists: %s", move.Source)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(move.Source), 0o755); err != nil {
		return err
	}
	return os.Rename(staged, move.Source)
}

func (s *taskArchiveFileStage) commit() error {
	if s == nil || s.done {
		return nil
	}
	s.done = true
	return os.RemoveAll(s.root)
}

// sealSkips checks every skipped name against the parent directory recorded
// for it, then writes that result into the stage journal. The caller does
// this before the archive row is committed. A failed check returns an error
// so staging rolls back and the row is not committed. The journal is replaced
// by a rename, including when the check fails, so a crash cannot leave a
// truncated move list.
func (s *taskArchiveFileStage) sealSkips(skips *archiveSkipJournal) error {
	if s == nil {
		return errors.New("nil task archive stage")
	}
	sealed := &archiveSkipJournal{}
	if skips != nil {
		sealed.Entries = append([]archiveSkipRecord(nil), skips.Entries...)
	}
	verifyErr := verifyArchiveSkipJournal(s.payload, sealed)
	sealed.Verified = verifyErr == nil
	s.journal.Skips = sealed
	writeErr := writeArchiveJournal(filepath.Join(s.root, "journal.json"), s.journal)
	if verifyErr != nil {
		sealed.Verified = false
		s.journal.Skips = sealed
		return errors.Join(verifyErr, writeErr)
	}
	if writeErr != nil {
		sealed.Verified = false
		s.journal.Skips = sealed
		return writeErr
	}
	return nil
}

func installTaskArchiveFiles(dataDir, extractedDir, taskID string, archiveID int64) (*taskArchiveRestoreFiles, error) {
	stage := &taskArchiveRestoreFiles{extracted: extractedDir}
	numericTaskID, err := strconv.ParseInt(taskID, 10, 64)
	if err != nil || numericTaskID <= 0 {
		return nil, fmt.Errorf("invalid restore task id %q", taskID)
	}
	sources := []restoredArchivePath{}
	workspace := filepath.Join(extractedDir, "files", "tasks", taskID)
	if _, err := os.Lstat(workspace); err == nil {
		sources = append(sources, restoredArchivePath{Source: workspace, Destination: filepath.Join(dataDir, "tasks", taskID)})
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	transcripts := filepath.Join(extractedDir, "files", "transcripts")
	entries, err := os.ReadDir(transcripts)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, entry := range entries {
		sources = append(sources, restoredArchivePath{
			Source: filepath.Join(transcripts, entry.Name()), Destination: filepath.Join(dataDir, "transcripts", entry.Name()),
		})
	}
	for _, move := range sources {
		if _, err := os.Lstat(move.Destination); err == nil {
			return nil, fmt.Errorf("restore destination already exists: %s", move.Destination)
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	stage.moves = sources
	journal := archiveRestoreJournal{ArchiveID: archiveID, TaskID: numericTaskID, Moves: sources}
	if err := writeArchiveJournal(filepath.Join(extractedDir, "restore-journal.json"), journal); err != nil {
		return nil, err
	}
	for _, move := range sources {
		if err := os.MkdirAll(filepath.Dir(move.Destination), 0o755); err != nil {
			_ = stage.rollback()
			return nil, err
		}
		if err := os.Rename(move.Source, move.Destination); err != nil {
			_ = stage.rollback()
			return nil, err
		}
	}
	return stage, nil
}

func (s *taskArchiveRestoreFiles) rollback() error {
	if s == nil || s.done {
		return nil
	}
	var errs []error
	for i := len(s.moves) - 1; i >= 0; i-- {
		move := s.moves[i]
		if _, err := os.Lstat(move.Destination); os.IsNotExist(err) {
			continue
		} else if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := os.Lstat(move.Source); err == nil {
			errs = append(errs, fmt.Errorf("restore rollback source exists: %s", move.Source))
			continue
		} else if !os.IsNotExist(err) {
			errs = append(errs, err)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(move.Source), archiveDirMode); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := os.Rename(move.Destination, move.Source); err != nil {
			errs = append(errs, err)
		}
	}
	s.done = true
	return errors.Join(errs...)
}

func (s *taskArchiveRestoreFiles) commit() error {
	if s == nil || s.done {
		return nil
	}
	s.done = true
	return os.RemoveAll(s.extracted)
}

// recoverTaskArchiveRestoreStages resolves file installs left by an interrupted
// restore. If PostgreSQL committed, installed files are authoritative and only
// the extraction directory is stale. Otherwise all completed renames are moved
// back so the persistent restore job can retry from a clean destination.
func recoverTaskArchiveRestoreStages(dataDir string, pg *pgdb.DB) error {
	parent := filepath.Join(taskArchiveRoot(dataDir), ".restore")
	entries, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		root := filepath.Join(parent, entry.Name())
		raw, err := os.ReadFile(filepath.Join(root, "restore-journal.json"))
		if os.IsNotExist(err) {
			// Extraction was interrupted before any destination rename.
			if err := os.RemoveAll(root); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var journal archiveRestoreJournal
		if err := json.Unmarshal(raw, &journal); err != nil {
			errs = append(errs, err)
			continue
		}
		restored, err := pg.IsTaskArchiveRestored(journal.ArchiveID)
		if errors.Is(err, pgdb.ErrTaskArchiveNotFound) && journal.TaskID > 0 {
			task, taskErr := pg.GetTask(journal.TaskID)
			if taskErr != nil {
				errs = append(errs, taskErr)
				continue
			}
			restored = task != nil
			err = nil
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if restored {
			if err := os.RemoveAll(root); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		stage := &taskArchiveRestoreFiles{extracted: root, moves: journal.Moves}
		if err := stage.rollback(); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := os.RemoveAll(root); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// recoverTaskArchiveStages resolves file renames left by an interrupted archive.
// A committed cold task already has a verified package, so stale staging can be
// discarded; otherwise files are moved back before the persistent job retries.
type taskArchiveLookup interface {
	GetTaskArchive(id int64) (*pgdb.TaskArchive, error)
}

func recoverTaskArchiveStages(dataDir string, pg taskArchiveLookup) error {
	parent := filepath.Join(taskArchiveRoot(dataDir), ".staging")
	entries, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		root := filepath.Join(parent, entry.Name())
		raw, err := os.ReadFile(filepath.Join(root, "journal.json"))
		if os.IsNotExist(err) {
			// Either staging died between creating the directory tree and writing the
			// journal — no rename had run, so payload holds nothing — or commit/rollback
			// failed part-way through removing the root, in which case payload only holds
			// copies already inside the package. Without a journal there is nothing to
			// roll back, and reporting an error here keeps the archive worker from ever
			// starting, so discard the directory instead.
			if err := os.RemoveAll(root); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var journal archiveStageJournal
		if err := json.Unmarshal(raw, &journal); err != nil {
			errs = append(errs, err)
			continue
		}
		archive, getErr := pg.GetTaskArchive(journal.ArchiveID)
		if getErr != nil {
			errs = append(errs, getErr)
			continue
		}
		// A committed archive, or a row removed after restore or delete, has
		// already left the package or the restored workspace as the copy that
		// matters. Deleting the stage does not roll those files back and does
		// not remove the package a queued restore still needs.
		if archive == nil || taskArchiveStageCommitted(archive.State) {
			if err := os.RemoveAll(root); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		stage := &taskArchiveFileStage{root: root, payload: filepath.Join(root, "payload"), journal: journal}
		if err := stage.rollback(); err != nil {
			errs = append(errs, err)
		}
		if archive.ArchivePath != "" {
			_ = os.Remove(archive.ArchivePath)
		}
	}
	return errors.Join(errs...)
}

// taskArchiveStageCommitted reports whether the archive row already has a
// package that is the source of truth. An interrupted archive is not in one
// of these states, and its stage is rolled back instead of deleted.
func taskArchiveStageCommitted(state string) bool {
	switch state {
	case pgdb.ArchiveReady, pgdb.RestoreQueued, pgdb.Restoring, pgdb.RestoreFailed,
		pgdb.DeleteQueued, pgdb.Deleting, pgdb.DeleteFailed:
		return true
	default:
		return false
	}
}

func recoverTaskArchiveDeletePackages(dataDir string, pg *pgdb.DB) error {
	root := taskArchiveRoot(dataDir)
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		marker := strings.LastIndex(name, ".deleting-")
		if marker < 0 {
			continue
		}
		archiveID, err := strconv.ParseInt(name[marker+len(".deleting-"):], 10, 64)
		if err != nil || archiveID <= 0 {
			continue
		}
		staged := filepath.Join(root, name)
		original := filepath.Join(root, name[:marker])
		archive, err := pg.GetTaskArchive(archiveID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if archive == nil {
			if err := os.Remove(staged); err != nil && !os.IsNotExist(err) {
				errs = append(errs, err)
			}
			continue
		}
		if archive.State == pgdb.DeleteQueued || archive.State == pgdb.Deleting || archive.State == pgdb.DeleteFailed {
			// The idempotent delete worker consumes the staged path directly.
			continue
		}
		if _, err := os.Lstat(original); err == nil {
			errs = append(errs, fmt.Errorf("archive delete recovery destination exists: %s", original))
			continue
		} else if !os.IsNotExist(err) {
			errs = append(errs, err)
			continue
		}
		if err := os.Rename(staged, original); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func stageTaskArchivePackageDelete(archivePath string, archiveID int64) (string, bool, error) {
	staged := archivePath + fmt.Sprintf(".deleting-%d", archiveID)
	if _, err := os.Lstat(staged); err == nil {
		if _, originalErr := os.Lstat(archivePath); originalErr == nil {
			return staged, false, errors.New("归档包原文件和删除暂存文件同时存在")
		} else if !os.IsNotExist(originalErr) {
			return staged, false, originalErr
		}
		return staged, true, nil
	} else if !os.IsNotExist(err) {
		return staged, false, err
	}
	if err := os.Rename(archivePath, staged); err == nil {
		return staged, true, nil
	} else if !os.IsNotExist(err) {
		return staged, false, err
	}
	return staged, false, nil
}

// errTaskArchiveSkipSymlink and errTaskArchiveSkipSpecial mean the entry is
// left out of the archive. The other sentinels are not skips: the walk did
// not store the entry, so a successful archive would let stage.commit delete
// it. errTaskArchiveReplacedByDirectory is a listed file that opened as a
// directory. errTaskArchiveTypeChanged is a listed special file or symlink
// whose type changed, including a confirmed skip that is no longer that type
// before the staged tree is removed. errTaskArchiveReparsePoint is a Windows
// reparse tag the archive cannot store. An AF_UNIX reparse tag is a socket
// and is skipped.
var (
	errTaskArchiveSkipSymlink         = errors.New("task archive symlink")
	errTaskArchiveSkipSpecial         = errors.New("task archive non-regular file")
	errTaskArchiveReplacedByDirectory = errors.New("task archive entry was replaced by a directory")
	errTaskArchiveTypeChanged         = errors.New("task archive entry type changed during walk")
	errTaskArchiveReparsePoint        = errors.New("task archive reparse point")
	errTaskArchiveSkipUnverified      = errors.New("task archive skipped name could not be verified")
)

func errTaskArchiveDirectory(path string) error {
	return &os.PathError{Op: "open", Path: path, Err: errTaskArchiveReplacedByDirectory}
}

func logTaskArchiveSkipSymlink(path string) {
	log.Printf("[task-archive] 跳过符号链接（归档不支持，不影响其它文件）：%s", path)
}

func logTaskArchiveSkipSpecial(path string) {
	log.Printf("[task-archive] 跳过非普通文件（归档不支持）：%s", path)
}

func storeOpenedTaskArchiveFile(w *tar.Writer, input io.ReadCloser, info fs.FileInfo, relative string, originalSize *int64) error {
	if err := writeTaskArchiveHeader(w, info, relative); err != nil {
		_ = input.Close()
		return err
	}
	*originalSize += info.Size()
	_, copyErr := io.Copy(w, input)
	return errors.Join(copyErr, input.Close())
}

// taskArchiveBeforeOpen, if set, runs after a path has been classified as a
// regular file and before that file is opened. The classification is the
// directory listing or a later fstatat of a listed special file. Tests replace
// the file in that window. Production leaves it nil.
var taskArchiveBeforeOpen func(path string)

func writeTaskArchiveHeader(w *tar.Writer, info fs.FileInfo, relative string) error {
	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	header.Name = filepath.ToSlash(relative)
	return w.WriteHeader(header)
}

func writeTaskArchivePackage(path, payloadDir string, snapshot *pgdb.TaskArchiveSnapshot) (originalSize, compressedSize int64, checksum string, skips *archiveSkipJournal, err error) {
	skips = &archiveSkipJournal{}
	if snapshot == nil {
		return 0, 0, "", nil, errors.New("nil task archive snapshot")
	}
	if err = os.MkdirAll(filepath.Dir(path), archiveDirMode); err != nil {
		return 0, 0, "", skips, err
	}
	manifestFile, err := os.OpenFile(
		filepath.Join(payloadDir, "manifest.json"),
		os.O_CREATE|os.O_TRUNC|os.O_WRONLY,
		archiveFileMode,
	)
	if err != nil {
		return 0, 0, "", skips, err
	}
	encodeErr := json.NewEncoder(manifestFile).Encode(snapshot)
	var syncErr error
	if encodeErr == nil {
		syncErr = manifestFile.Sync()
	}
	if err := errors.Join(encodeErr, syncErr, manifestFile.Close()); err != nil {
		return 0, 0, "", skips, err
	}
	temporary := path + ".partial"
	_ = os.Remove(temporary)
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, archiveFileMode)
	if err != nil {
		return 0, 0, "", skips, err
	}
	committed := false
	defer func() {
		_ = file.Close()
		if !committed {
			_ = os.Remove(temporary)
		}
	}()
	hasher := sha256.New()
	multi := io.MultiWriter(file, hasher)
	encoder, err := zstd.NewWriter(multi,
		zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(10)),
		zstd.WithEncoderCRC(true),
	)
	if err != nil {
		return 0, 0, "", skips, err
	}
	tarWriter := tar.NewWriter(encoder)
	walkErr := archivePayloadFiles(tarWriter, payloadDir, &originalSize, skips)
	if walkErr != nil {
		_ = tarWriter.Close()
		_ = encoder.Close()
		return 0, 0, "", skips, walkErr
	}
	if err := tarWriter.Close(); err != nil {
		_ = encoder.Close()
		return 0, 0, "", skips, err
	}
	if err := encoder.Close(); err != nil {
		return 0, 0, "", skips, err
	}
	if err := file.Sync(); err != nil {
		return 0, 0, "", skips, err
	}
	if err := file.Close(); err != nil {
		return 0, 0, "", skips, err
	}
	stat, err := os.Stat(temporary)
	if err != nil {
		return 0, 0, "", skips, err
	}
	compressedSize = stat.Size()
	checksum = hex.EncodeToString(hasher.Sum(nil))
	if err := os.Rename(temporary, path); err != nil {
		return 0, 0, "", skips, err
	}
	if err := os.Chmod(path, archiveFileMode); err != nil {
		return 0, 0, "", skips, err
	}
	committed = true
	return originalSize, compressedSize, checksum, skips, nil
}

func extractTaskArchivePackage(path, expectedSHA, destination string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	if expectedSHA != "" {
		hasher := sha256.New()
		if _, err := io.Copy(hasher, file); err != nil {
			return err
		}
		if hex.EncodeToString(hasher.Sum(nil)) != strings.ToLower(expectedSHA) {
			return errors.New("task archive checksum mismatch")
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	decoder, err := zstd.NewReader(file)
	if err != nil {
		return err
	}
	defer decoder.Close()
	tarReader := tar.NewReader(decoder)
	if err := os.MkdirAll(destination, archiveDirMode); err != nil {
		return err
	}
	var entries int
	var total int64
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		entries++
		if entries > maxArchiveFiles || header.Size < 0 || total+header.Size > maxArchiveBytes {
			return errors.New("task archive exceeds extraction safety limits")
		}
		total += header.Size
		clean := filepath.Clean(filepath.FromSlash(header.Name))
		if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe task archive path %q", header.Name)
		}
		target := filepath.Join(destination, clean)
		if relative, err := filepath.Rel(destination, target); err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe task archive target %q", header.Name)
		}
		if err := extractArchiveEntry(destination, clean, header, tarReader); err != nil {
			return err
		}
	}
	return nil
}
