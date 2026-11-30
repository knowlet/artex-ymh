package server

import (
	"encoding/binary"
	"runtime"
	"strings"
	"unicode/utf16"
	"unsafe"
)

// archiveSkipRecord is one name left out of the archive. The parent is the
// directory that contained it, identified by device and inode (or the Windows
// volume serial and file index), not by the path recorded at the walk. A later
// rename of that directory still resolves to the same record. Kind is the
// platform file type that authorized the skip. On Windows a reparse point is
// identified by the tag, because Go reports both a junction and a cloud
// placeholder as ModeIrregular.
type archiveSkipRecord struct {
	ParentDev  uint64 `json:"parent_dev"`
	ParentIno  uint64 `json:"parent_ino"`
	Name       string `json:"name"`
	Kind       uint32 `json:"kind"`
	ReparseTag uint32 `json:"reparse_tag,omitempty"`
	HasReparse bool   `json:"has_reparse,omitempty"`
}

// archiveSkipJournal is stored on the stage before the archive row is
// committed. Verified is true only after every entry was checked against the
// directory that still has that parent identity. A missing journal, or
// Verified false, has not passed that check.
type archiveSkipJournal struct {
	Verified bool                `json:"verified"`
	Entries  []archiveSkipRecord `json:"entries,omitempty"`
}

// archiveSkipJournalAllowsDelete reports whether the staged tree has no
// skipped name and the check completed. Any other journal is kept: a check
// that failed, a check that never ran, or a name that was left out of the
// archive. Removing those trees deletes a replacement that the check cannot
// still prove is unchanged.
func archiveSkipJournalAllowsDelete(j *archiveSkipJournal) bool {
	return j != nil && j.Verified && len(j.Entries) == 0
}

func skipNameOK(name string) bool {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
		return false
	}
	// A backslash is a path separator only on Windows. On Unix it is one
	// directory entry, and fstatat must be allowed to see it.
	if runtime.GOOS == "windows" && strings.Contains(name, `\`) {
		return false
	}
	return true
}

// skipRecordMatches reports whether the name observed from its parent is still
// the skipped entry. A reparse tag has to match exactly. Kind alone does not
// distinguish a junction from a cloud placeholder.
func skipRecordMatches(rec archiveSkipRecord, kind uint32, hasReparse bool, tag uint32) error {
	if rec.HasReparse || hasReparse {
		if rec.HasReparse && hasReparse && rec.ReparseTag == tag {
			return nil
		}
		return errTaskArchiveTypeChanged
	}
	if rec.Kind != kind {
		return errTaskArchiveTypeChanged
	}
	return nil
}

// archiveBothDirInfoLayout is FILE_ID_BOTH_DIR_INFO as Go reads it from
// GetFileInformationByHandleEx. EaSize is the reparse tag when the entry is a
// reparse point. The Windows directory walk parses this layout; the offsets
// are checked on every platform.
type archiveBothDirInfoLayout struct {
	NextEntryOffset uint32
	FileIndex       uint32
	CreationTime    int64
	LastAccessTime  int64
	LastWriteTime   int64
	ChangeTime      int64
	EndOfFile       uint64
	AllocationSize  uint64
	FileAttributes  uint32
	FileNameLength  uint32
	EaSize          uint32
	ShortNameLength uint32
	ShortName       [12]uint16
	FileID          uint64
	FileName        uint16
}

type archiveBothDirEntry struct {
	next int
	attr uint32
	ea   uint32
	name string
}

func archiveBothDirEntryAt(buf []byte, offset int) (archiveBothDirEntry, bool) {
	nameOff := int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileName))
	attrOff := int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileAttributes))
	lenOff := int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileNameLength))
	eaOff := int(unsafe.Offsetof(archiveBothDirInfoLayout{}.EaSize))
	if offset < 0 || len(buf) < offset+nameOff {
		return archiveBothDirEntry{}, false
	}
	b := buf[offset:]
	next := int(binary.LittleEndian.Uint32(b[0:4]))
	nameLen := binary.LittleEndian.Uint32(b[lenOff : lenOff+4])
	if nameLen > 1<<20 || nameLen%2 != 0 || offset+nameOff+int(nameLen) > len(buf) {
		return archiveBothDirEntry{}, false
	}
	raw := b[nameOff : nameOff+int(nameLen)]
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	return archiveBothDirEntry{
		next: next,
		attr: binary.LittleEndian.Uint32(b[attrOff : attrOff+4]),
		ea:   binary.LittleEndian.Uint32(b[eaOff : eaOff+4]),
		name: string(utf16.Decode(units)),
	}, true
}
