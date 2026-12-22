package service

import (
	"path/filepath"
	"strings"
	"testing"
)

// clearEnvironment setzt alle übernommenen Variablen für die Dauer des Tests
// auf einen definierten Ausgangszustand.
func clearEnvironment(t *testing.T) {
	t.Helper()
	for _, key := range EnvironmentVariables {
		t.Setenv(key, "")
	}
}

func TestServiceEnvironmentCollectsSupportedVariables(t *testing.T) {
	clearEnvironment(t)
	cache := filepath.Join(t.TempDir(), "cache")
	t.Setenv("VBX_PLUGIN_PATH", "plugins- lokal")
	t.Setenv("VBX_PLUGIN_CACHE", cache)
	t.Setenv("VBX_FFMPEG", "ffmpeg")

	got, err := ServiceEnvironment()
	if err != nil {
		t.Fatalf("unerwarteter Fehler: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("Zuweisungen: %v", got)
	}
	if got[0] != "VBX_FFMPEG=ffmpeg" {
		t.Errorf("VBX_FFMPEG: %q", got[0])
	}
	wantPlugin, _ := filepath.Abs("plugins- lokal")
	if got[1] != "VBX_PLUGIN_PATH="+filepath.Clean(wantPlugin) {
		t.Errorf("VBX_PLUGIN_PATH: %q", got[1])
	}
	if got[2] != "VBX_PLUGIN_CACHE="+filepath.Clean(cache) {
		t.Errorf("VBX_PLUGIN_CACHE: %q", got[2])
	}
}

func TestServiceEnvironmentSkipsUnsetVariables(t *testing.T) {
	clearEnvironment(t)
	got, err := ServiceEnvironment()
	if err != nil {
		t.Fatalf("unerwarteter Fehler: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("Zuweisungen: %v", got)
	}
}

func TestServiceEnvironmentRejectsLineBreaks(t *testing.T) {
	clearEnvironment(t)
	t.Setenv("VBX_PLUGIN_PATH", "a\nb")
	if _, err := ServiceEnvironment(); err == nil {
		t.Fatal("Fehler bei Zeilenumbruch erwartet")
	}
}

func TestNormalizeEnvironmentValue(t *testing.T) {
	// Reine Befehlsnamen bleiben unverändert, damit der Dienst sie über PATH
	// findet.
	if got := normalizeEnvironmentValue("VBX_FFMPEG", "ffmpeg"); got != "ffmpeg" {
		t.Errorf("Befehlsname: %q", got)
	}

	absExe := filepath.Join(t.TempDir(), "ffmpeg.exe")
	if got := normalizeEnvironmentValue("VBX_FFMPEG", absExe); got != filepath.Clean(absExe) {
		t.Errorf("absoluter Pfad: %q", got)
	}

	relExe := filepath.Join("tools", "ffmpeg.exe")
	wantExe, _ := filepath.Abs(relExe)
	if got := normalizeEnvironmentValue("VBX_FFMPEG", relExe); got != filepath.Clean(wantExe) {
		t.Errorf("relativer Pfad: %q, erwartet %q", got, filepath.Clean(wantExe))
	}

	wantDir, _ := filepath.Abs("plugin-dir")
	if got := normalizeEnvironmentValue("VBX_PLUGIN_PATH", "plugin-dir"); got != filepath.Clean(wantDir) {
		t.Errorf("Plugin-Verzeichnis: %q, erwartet %q", got, filepath.Clean(wantDir))
	}
}

func TestSystemdEnvironmentValue(t *testing.T) {
	cases := []struct{ in, want string }{
		{`VBX_PLUGIN_PATH=/opt/vbx/plugins`, `"VBX_PLUGIN_PATH=/opt/vbx/plugins"`},
		{`VBX_PLUGIN_PATH=/opt/vbx plugins`, `"VBX_PLUGIN_PATH=/opt/vbx plugins"`},
		{`VBX_FFMPEG=C:\tools\ffmpeg.exe`, `"VBX_FFMPEG=C:\\tools\\ffmpeg.exe"`},
		{`A="b"`, `"A=\"b\""`},
		{`A=100%`, `"A=100%%"`},
	}
	for _, c := range cases {
		if got := systemdEnvironmentValue(c.in); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
}

func TestEnvironmentVariables(t *testing.T) {
	want := []string{"VBX_FFMPEG", "VBX_PLUGIN_PATH", "VBX_PLUGIN_CACHE", "VBX_SIGN_DIR"}
	if strings.Join(EnvironmentVariables, ",") != strings.Join(want, ",") {
		t.Fatalf("Variablen: %v", EnvironmentVariables)
	}
}

func TestServiceEnvironmentNormalizesSignDir(t *testing.T) {
	clearEnvironment(t)
	rel := filepath.Join("sign", "keys")
	t.Setenv("VBX_SIGN_DIR", rel)

	got, err := ServiceEnvironment()
	if err != nil {
		t.Fatalf("unerwarteter Fehler: %v", err)
	}
	wantAbs, _ := filepath.Abs(rel)
	want := "VBX_SIGN_DIR=" + filepath.Clean(wantAbs)
	if len(got) != 1 || got[0] != want {
		t.Fatalf("Zuweisungen: %v, erwartet %q", got, want)
	}
}
