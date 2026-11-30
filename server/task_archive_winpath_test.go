package server

import (
	"strings"
	"testing"
)

func TestExtendedLengthPath(t *testing.T) {
	short := `C:\` + strings.Repeat("a", 244)
	if len(short) != 247 {
		t.Fatalf("short length %d", len(short))
	}
	if got := extendedLengthPath(short); got != short {
		t.Fatalf("short path changed to %q", got)
	}

	long := `C:\` + strings.Repeat("a", 245)
	if len(long) != 248 {
		t.Fatalf("long length %d", len(long))
	}
	if got, want := extendedLengthPath(long), `\\?\`+long; got != want {
		t.Fatalf("long path = %q, want %q", got, want)
	}

	slash := `C:/` + strings.Repeat("b", 250)
	wantSlash := `\\?\C:\` + strings.Repeat("b", 250)
	if got := extendedLengthPath(slash); got != wantSlash {
		t.Fatalf("slash path = %q, want %q", got, wantSlash)
	}

	unc := `\\server\share\` + strings.Repeat("c", 240)
	wantUNC := `\\?\UNC\server\share\` + strings.Repeat("c", 240)
	if got := extendedLengthPath(unc); got != wantUNC {
		t.Fatalf("UNC path = %q, want %q", got, wantUNC)
	}
	uncSlash := `//server/share/` + strings.Repeat("c", 240)
	if got := extendedLengthPath(uncSlash); got != wantUNC {
		t.Fatalf("UNC slash path = %q, want %q", got, wantUNC)
	}

	dotdot := `C:\foo\..\` + strings.Repeat("d", 250)
	wantDot := `\\?\C:\` + strings.Repeat("d", 250)
	if got := extendedLengthPath(dotdot); got != wantDot {
		t.Fatalf("cleaned path = %q, want %q", got, wantDot)
	}

	already := `\\?\C:\` + strings.Repeat("e", 300)
	if got := extendedLengthPath(already); got != already {
		t.Fatalf("extended path changed to %q", got)
	}
	nt := `\??\C:\` + strings.Repeat("e", 300)
	if got := extendedLengthPath(nt); got != nt {
		t.Fatalf(`\??\ path changed to %q`, got)
	}
	device := `\\.\` + strings.Repeat("p", 300)
	if got := extendedLengthPath(device); got != device {
		t.Fatalf("device path changed to %q", got)
	}

	if got := extendedLengthPath(`notes.txt`); got != `notes.txt` {
		t.Fatalf("relative path changed to %q", got)
	}
}
