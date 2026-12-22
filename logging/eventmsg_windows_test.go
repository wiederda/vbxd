//go:build windows

package logging

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestMessageFileFormat prüft, dass die erzeugte Nachrichtendatei von Windows
// geladen und für alle VBX-Event-IDs aufgelöst werden kann.
func TestMessageFileFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vbxmsg.dll")
	if err := os.WriteFile(path, messageFileBytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	h, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_AS_DATAFILE)
	if err != nil {
		t.Fatalf("LoadLibraryEx: %v", err)
	}
	defer windows.FreeLibrary(h)

	arg := windows.StringToUTF16Ptr("Testmeldung")
	args := []uintptr{uintptr(unsafe.Pointer(arg))}
	for _, id := range []uint32{1100, 1101, 1102, 1103, 1104, 1105, 1106} {
		buf := make([]uint16, 1024)
		n, err := windows.FormatMessage(
			windows.FORMAT_MESSAGE_FROM_HMODULE|windows.FORMAT_MESSAGE_ARGUMENT_ARRAY,
			uintptr(h), id, 0, buf, (*byte)(unsafe.Pointer(&args[0])))
		if err != nil || n == 0 {
			t.Fatalf("Event-ID %d: FormatMessage: n=%d err=%v", id, n, err)
		}
		if got := windows.UTF16ToString(buf); got != "Testmeldung" {
			t.Fatalf("Event-ID %d: unerwarteter Text %q", id, got)
		}
	}

	buf := make([]uint16, 1024)
	if _, err := windows.FormatMessage(windows.FORMAT_MESSAGE_FROM_HMODULE, uintptr(h), 999, 0, buf, nil); err == nil {
		t.Fatal("Event-ID 999 sollte außerhalb der Nachrichtentabelle liegen")
	}
}

// TestEnsureMessageFile prüft Ablage, Wiederverwendung und Reparatur der
// Nachrichtendatei.
func TestEnsureMessageFile(t *testing.T) {
	t.Setenv("ProgramData", t.TempDir())

	path, err := ensureMessageFile()
	if err != nil {
		t.Fatal(err)
	}
	want := messageFileBytes()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatal("Nachrichtendatei hat unerwarteten Inhalt")
	}

	// Ein zweiter Aufruf darf die vorhandene Datei unverändert lassen.
	again, err := ensureMessageFile()
	if err != nil {
		t.Fatal(err)
	}
	if again != path {
		t.Fatalf("unerwarteter Pfad: %q", again)
	}

	// Eine beschädigte Datei wird ersetzt.
	if err := os.WriteFile(path, []byte("kaputt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureMessageFile(); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatal("beschädigte Nachrichtendatei wurde nicht ersetzt")
	}
}
