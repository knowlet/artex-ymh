//go:build unix

package server

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/sys/unix"
)

// A relative path longer than PATH_MAX still restores when each component
// fits in a directory. The joined path cannot be opened with os.Open.
func TestTaskArchiveRestoresPathBeyondPATHMAX(t *testing.T) {
	const want = 4357
	parts := longArchiveParts(want)
	rel := strings.Join(parts, "/")
	if len(rel) != want {
		t.Fatalf("relative path is %d bytes", len(rel))
	}
	for _, part := range parts {
		if len(part) == 0 || len(part) > 255 {
			t.Fatalf("component length %d", len(part))
		}
	}
	body := []byte("restored-long")
	var compressed bytes.Buffer
	encoder, err := zstd.NewWriter(&compressed)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(encoder)
	if err := tw.WriteHeader(&tar.Header{Name: rel, Mode: 0o600, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Close(); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "archive.tar.zst")
	if err := os.WriteFile(archive, compressed.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	extracted := t.TempDir()
	fdsBefore := openFDCount()
	if err := extractTaskArchivePackage(archive, "", extracted); err != nil {
		t.Fatal(err)
	}
	if fdsAfter := openFDCount(); fdsBefore >= 0 && fdsAfter != fdsBefore {
		t.Errorf("open file descriptors before=%d after=%d", fdsBefore, fdsAfter)
	}
	full := extracted + "/" + rel
	if _, err := os.Open(full); !errors.Is(err, syscall.ENAMETOOLONG) {
		t.Fatalf("os.Open restored (%d bytes) = %v, want ENAMETOOLONG", len(full), err)
	}
	got, err := readTreeAt(extracted, parts)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(body) {
		t.Fatalf("restored %q", got)
	}
}

func longArchiveParts(want int) []string {
	const comp = 200
	const file = "payload.bin"
	var parts []string
	length := 0
	for {
		sep := 0
		if len(parts) > 0 {
			sep = 1
		}
		if length+sep+comp+1+len(file) > want {
			break
		}
		parts = append(parts, strings.Repeat("a", comp))
		length += sep + comp
	}
	sep := 0
	if len(parts) > 0 {
		sep = 1
	}
	filler := want - (length + sep + 1 + len(file))
	parts = append(parts, strings.Repeat("b", filler))
	parts = append(parts, file)
	return parts
}

func readTreeAt(root string, parts []string) ([]byte, error) {
	fd, err := openArchiveRoot(root)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	dirfd := fd
	for i, part := range parts {
		last := i == len(parts)-1
		flags := unix.O_RDONLY | unix.O_CLOEXEC
		if !last {
			flags |= unix.O_DIRECTORY | unix.O_NOFOLLOW
		}
		next, err := openatArchive(dirfd, part, flags)
		if dirfd != fd {
			_ = unix.Close(dirfd)
		}
		if err != nil {
			return nil, err
		}
		dirfd = next
		if last {
			file := os.NewFile(uintptr(next), part)
			body, readErr := io.ReadAll(file)
			closeErr := file.Close()
			return body, errors.Join(readErr, closeErr)
		}
	}
	return nil, errors.New("empty archive path")
}

func openFDCount() int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(entries)
}
