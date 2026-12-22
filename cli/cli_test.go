package cli

import (
	"runtime"
	"strings"
	"testing"
)

func TestParseFlagsInstallOptions(t *testing.T) {
	pos, f, err := ParseFlags([]string{"konfig.json", "--exe", `C:\vbxd.exe`, "--log-level=debug", "--log-file", "dienstant.log", "--purge"})
	if err != nil {
		t.Fatalf("unerwarteter Fehler: %v", err)
	}
	if len(pos) != 1 || pos[0] != "konfig.json" {
		t.Fatalf("Positionen: %v", pos)
	}
	if f.Exe != `C:\vbxd.exe` || f.LogLevel != "debug" || f.LogFile != "dienstant.log" || !f.Purge {
		t.Fatalf("Flags: %+v", f)
	}
}

func TestParseFlagsRejectsRemovedOptions(t *testing.T) {
	for _, option := range []string{"--config", "--name", "--start", "--user", "--console"} {
		if _, _, err := ParseFlags([]string{option, "wert"}); err == nil {
			t.Errorf("%s: Fehler erwartet", option)
		}
	}
}

func TestStartHint(t *testing.T) {
	got := StartHint("MeinDienst")
	if runtime.GOOS == "windows" {
		if !strings.HasPrefix(got, "sc.exe start ") {
			t.Fatalf("Windows-Hinweis: %q", got)
		}
		return
	}
	if !strings.HasPrefix(got, "systemctl start vbxd-") {
		t.Fatalf("Linux-Hinweis: %q", got)
	}
}
