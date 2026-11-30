package server

import (
	"encoding/binary"
	"errors"
	"testing"
	"unsafe"
)

func TestSkipRecordReparseTagIsVerified(t *testing.T) {
	const irregular uint32 = 1 << 11
	junction := archiveSkipRecord{
		Kind:       irregular,
		HasReparse: true,
		ReparseTag: archiveReparseTagMountPoint,
	}
	if err := skipRecordMatches(junction, irregular, true, archiveReparseTagCloud); !errors.Is(err, errTaskArchiveTypeChanged) {
		t.Fatalf("cloud placeholder error = %v, want a type change", err)
	}
	if err := skipRecordMatches(junction, irregular, true, archiveReparseTagMountPoint); err != nil {
		t.Fatalf("same junction tag: %v", err)
	}
	if err := skipRecordMatches(junction, irregular, false, 0); !errors.Is(err, errTaskArchiveTypeChanged) {
		t.Fatalf("cleared reparse error = %v, want a type change", err)
	}
	fifo := archiveSkipRecord{Kind: 0x1000}
	if err := skipRecordMatches(fifo, 0x8000, false, 0); err == nil {
		t.Fatal("regular file matched a skipped fifo")
	}
	if err := skipRecordMatches(fifo, 0x1000, false, 0); err != nil {
		t.Fatalf("same fifo kind: %v", err)
	}
}

func TestArchiveBothDirInfoCarriesReparseTag(t *testing.T) {
	nameOff := int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileName))
	if nameOff != 104 {
		t.Fatalf("FILE_ID_BOTH_DIR_INFO name offset = %d, want 104", nameOff)
	}
	const name = "link"
	units := []uint16{'l', 'i', 'n', 'k'}
	buf := make([]byte, nameOff+len(units)*2)
	binary.LittleEndian.PutUint32(buf[int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileAttributes)):], 0x400)
	binary.LittleEndian.PutUint32(buf[int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileNameLength)):], uint32(len(units)*2))
	binary.LittleEndian.PutUint32(buf[int(unsafe.Offsetof(archiveBothDirInfoLayout{}.EaSize)):], archiveReparseTagCloud)
	binary.LittleEndian.PutUint64(buf[int(unsafe.Offsetof(archiveBothDirInfoLayout{}.FileID)):], 0x1122334455667788)
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[nameOff+i*2:], u)
	}
	ent, ok := archiveBothDirEntryAt(buf, 0)
	if !ok {
		t.Fatal("entry did not parse")
	}
	if ent.name != name || ent.attr != 0x400 || ent.ea != archiveReparseTagCloud || ent.fileID != 0x1122334455667788 {
		t.Fatalf("entry = %+v", ent)
	}
	if _, ok := archiveBothDirEntryAt(buf[:nameOff-1], 0); ok {
		t.Fatal("truncated entry parsed")
	}
}

func TestArchiveSkipIndexIsByParent(t *testing.T) {
	entries := []archiveSkipRecord{
		{ParentDev: 1, ParentIno: 2, Name: "a"},
		{ParentDev: 1, ParentIno: 3, Name: "b"},
		{ParentDev: 1, ParentIno: 2, Name: "c"},
	}
	index := indexArchiveSkips(entries)
	got := index[archiveParentKey{dev: 1, ino: 2}]
	if len(got) != 2 || entries[got[0]].Name != "a" || entries[got[1]].Name != "c" {
		t.Fatalf("parent 1:2 indexes = %v", got)
	}
	if len(index[archiveParentKey{dev: 1, ino: 3}]) != 1 || entries[index[archiveParentKey{dev: 1, ino: 3}][0]].Name != "b" {
		t.Fatal("parent 1:3 was not indexed")
	}
	if indexArchiveSkips(nil) != nil {
		t.Fatal("empty skip list built an index")
	}
}
