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
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[nameOff+i*2:], u)
	}
	ent, ok := archiveBothDirEntryAt(buf, 0)
	if !ok {
		t.Fatal("entry did not parse")
	}
	if ent.name != name || ent.attr != 0x400 || ent.ea != archiveReparseTagCloud {
		t.Fatalf("entry = %+v", ent)
	}
	if _, ok := archiveBothDirEntryAt(buf[:nameOff-1], 0); ok {
		t.Fatal("truncated entry parsed")
	}
}

func TestArchiveSkipJournalDeleteRule(t *testing.T) {
	if archiveSkipJournalAllowsDelete(nil) {
		t.Fatal("missing skip journal allows delete")
	}
	if archiveSkipJournalAllowsDelete(&archiveSkipJournal{}) {
		t.Fatal("unverified journal allows delete")
	}
	if archiveSkipJournalAllowsDelete(&archiveSkipJournal{Verified: true, Entries: []archiveSkipRecord{{Name: "a"}}}) {
		t.Fatal("verified skipped name allows delete")
	}
	if !archiveSkipJournalAllowsDelete(&archiveSkipJournal{Verified: true}) {
		t.Fatal("verified empty journal does not allow delete")
	}
}
