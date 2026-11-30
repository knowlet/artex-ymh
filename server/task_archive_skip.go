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

// archiveSkipJournal is the set of names left out of one archive. Verified is
// true only after every entry was checked against the directory that still
// has that parent identity. The check runs before the archive row is
// committed. It does not keep the stage afterwards: a failed check rolls the
// stage back, and a successful commit deletes it.
//
// byParent indexes Entries by parent identity. It is rebuilt when entries are
// copied into the stage journal, and it is not serialized.
type archiveSkipJournal struct {
	Verified bool                `json:"verified"`
	Entries  []archiveSkipRecord `json:"entries,omitempty"`
	byParent map[archiveParentKey][]int
}

// archiveParentKey is the parent directory's device and inode, or on Windows
// its volume serial and file index.
type archiveParentKey struct {
	dev uint64
	ino uint64
}

func (j *archiveSkipJournal) add(rec archiveSkipRecord) {
	index := len(j.Entries)
	j.Entries = append(j.Entries, rec)
	if j.byParent == nil {
		j.byParent = make(map[archiveParentKey][]int)
	}
	key := archiveParentKey{dev: rec.ParentDev, ino: rec.ParentIno}
	j.byParent[key] = append(j.byParent[key], index)
}

func (j *archiveSkipJournal) parentIndexes(dev, ino uint64) []int {
	if j == nil || j.byParent == nil {
		return nil
	}
	return j.byParent[archiveParentKey{dev: dev, ino: ino}]
}

// indexArchiveSkips groups entry positions by parent identity. Verification
// walks the tree once and looks up only the names recorded for the directory
// it is in.
func indexArchiveSkips(entries []archiveSkipRecord) map[archiveParentKey][]int {
	if len(entries) == 0 {
		return nil
	}
	out := make(map[archiveParentKey][]int, len(entries))
	for i := range entries {
		key := archiveParentKey{dev: entries[i].ParentDev, ino: entries[i].ParentIno}
		out[key] = append(out[key], i)
	}
	return out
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
	next   int
	attr   uint32
	ea     uint32
	fileID uint64
	name   string
}

func archiveBothDirEntryAt(buf []byte, offset int) (archiveBothDirEntry, bool) {
	nameOff := int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileName))
	attrOff := int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileAttributes))
	lenOff := int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileNameLength))
	eaOff := int(unsafe.Offsetof(archiveBothDirInfoLayout{}.EaSize))
	idOff := int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileID))
	if offset < 0 || idOff < 0 || idOff+8 > nameOff || len(buf) < offset+nameOff {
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
		next:   next,
		attr:   binary.LittleEndian.Uint32(b[attrOff : attrOff+4]),
		ea:     binary.LittleEndian.Uint32(b[eaOff : eaOff+4]),
		fileID: binary.LittleEndian.Uint64(b[idOff : idOff+8]),
		name:   string(utf16.Decode(units)),
	}, true
}
