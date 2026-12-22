package logging

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vbx-core/host"
)

func TestLevelFilteringAndFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.log")
	l, err := New(Options{Level: "warning", File: path})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	l.Debugf("debug")
	l.Infof("info")
	l.Warnf("warnung")
	l.Errorf("fehler")
	l.Criticalf("kritisch")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"warnung", "fehler", "kritisch"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q fehlt in der Logdatei", want)
		}
	}
	for _, unwanted := range []string{"debug", "[INFO] info"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("%q wurde trotz Level warning geschrieben", unwanted)
		}
	}
}

func TestParseLevel(t *testing.T) {
	ok := map[string]host.Level{
		"":         host.LevelInfo,
		"debug":    host.LevelDebug,
		"INFO":     host.LevelInfo,
		"warn":     host.LevelWarning,
		"warning":  host.LevelWarning,
		"error":    host.LevelError,
		"critical": host.LevelCritical,
		"fatal":    host.LevelCritical,
	}
	for in, want := range ok {
		if got, err := ParseLevel(in); err != nil || got != want {
			t.Errorf("ParseLevel(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseLevel("quatsch"); err == nil {
		t.Error("ungültiger Level akzeptiert")
	}
}

// TestSizeRotationArchives prüft die Größenrotation: Archivnamen nach dem
// Muster Name_YYYYMMDD_HHMMSS.log.bak, Aufbewahrung nach max_files und eine
// weiterhin vorhandene aktive Datei.
func TestSizeRotationArchives(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rot.log")
	l, err := New(Options{Level: "debug", File: path, Rotation: Rotation{
		Type: "size", MaxFileSize: 4096, MaxFiles: 2,
	}})
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("x", 1024) + "\n"
	for i := 0; i < 20; i++ {
		l.Infof("%s", line)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("aktuelle Logdatei fehlt: %v", err)
	}
	archives := logArchives(t, dir)
	if len(archives) != 2 {
		t.Fatalf("Archivdateien: %v (erwartet 2)", archives)
	}
	for _, name := range archives {
		if !isArchiveName(name, "rot_") {
			t.Errorf("unerwarteter Archivname: %q", name)
		}
	}
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Fatal("früheres Nummernschema darf nicht mehr entstehen")
	}
}

// TestNoRotationWithoutConfig stellt sicher, dass ohne konfigurierte Rotation
// keine Archivdateien angelegt werden.
func TestNoRotationWithoutConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plain.log")
	l, err := New(Options{Level: "debug", File: path})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		l.Infof("%s", strings.Repeat("x", 1024))
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if archives := logArchives(t, dir); len(archives) != 0 {
		t.Fatalf("unerwartete Archivdateien: %v", archives)
	}
}

// TestDailyRotationWithoutWrites prüft, dass die Tagesrotation durch den
// Tageswechsel ausgelöst wird, ohne dass ein neuer Logeintrag geschrieben wird.
func TestDailyRotationWithoutWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daily.log")
	var clock atomic.Int64
	start := time.Date(2026, 12, 14, 23, 59, 0, 0, time.Local)
	clock.Store(start.UnixNano())

	// Die Datei existiert bereits am Vortag; so entspricht der Zeitstempel
	// dem simulierten Stand.
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, start, start); err != nil {
		t.Fatal(err)
	}

	oldPoll := dailyPoll
	dailyPoll = 5 * time.Millisecond
	defer func() { dailyPoll = oldPoll }()

	l, err := New(Options{
		Level: "debug", File: path,
		Rotation: Rotation{Type: "daily", MaxFiles: 2},
		now:      func() time.Time { return time.Unix(0, clock.Load()) },
	})
	if err != nil {
		t.Fatal(err)
	}
	l.Infof("erste Zeile")

	// Tageswechsel simulieren; der Rotationslauf darf ohne weitere Einträge
	// erfolgen.
	clock.Store(start.Add(2 * time.Minute).UnixNano())
	deadline := time.Now().Add(2 * time.Second)
	for len(logArchives(t, dir)) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	l.Infof("zweite Zeile")
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	archives := logArchives(t, dir)
	if len(archives) != 1 {
		t.Fatalf("Archivdateien: %v (erwartet 1)", archives)
	}
	old, err := os.ReadFile(filepath.Join(dir, archives[0]))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(old), "erste Zeile") {
		t.Fatalf("Archiv enthält die erste Zeile nicht: %q", old)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(current), "zweite Zeile") {
		t.Fatalf("aktive Datei enthält die zweite Zeile nicht: %q", current)
	}
	if strings.Contains(string(current), "erste Zeile") {
		t.Fatalf("aktive Datei enthält weiterhin die rotierte Zeile: %q", current)
	}
}

// TestDailyRotationOnStartup prüft, dass eine über Nacht liegen gebliebene
// Logdatei beim ersten Lauf am Folgetag archiviert wird, ohne dass zuvor ein
// neuer Eintrag geschrieben wurde.
func TestDailyRotationOnStartup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "overnight.log")
	previous := time.Date(2026, 12, 14, 18, 0, 0, 0, time.Local)
	if err := os.WriteFile(path, []byte("gestriger Eintrag\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, previous, previous); err != nil {
		t.Fatal(err)
	}

	oldPoll := dailyPoll
	dailyPoll = 5 * time.Millisecond
	defer func() { dailyPoll = oldPoll }()

	now := time.Date(2026, 12, 15, 0, 5, 0, 0, time.Local)
	l, err := New(Options{
		Level: "debug", File: path,
		Rotation: Rotation{Type: "daily", MaxFiles: 2},
		now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	deadline := time.Now().Add(2 * time.Second)
	for len(logArchives(t, dir)) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	archives := logArchives(t, dir)
	if len(archives) != 1 {
		t.Fatalf("Archivdateien: %v (erwartet 1)", archives)
	}
	data, err := os.ReadFile(filepath.Join(dir, archives[0]))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "gestriger Eintrag") {
		t.Fatalf("Archiv enthält den alten Inhalt nicht: %q", data)
	}
}

// TestMultipleArchivesPerDay prüft, dass mehrere Rotationen am selben Tag
// eindeutige, chronologisch sortierbare Archivnamen erhalten.
func TestMultipleArchivesPerDay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "multi.log")
	now := time.Date(2026, 12, 14, 14, 35, 22, 0, time.Local)
	l, err := New(Options{
		Level: "debug", File: path,
		Rotation: Rotation{Type: "size", MaxFileSize: 200, MaxFiles: 5},
		now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		l.Infof("%s", strings.Repeat("y", 60))
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	archives := logArchives(t, dir)
	if len(archives) < 3 {
		t.Fatalf("zu wenige Archivdateien: %v", archives)
	}
	if len(archives) > 5 {
		t.Fatalf("max_files überschritten: %v", archives)
	}
	seen := map[string]bool{}
	for _, name := range archives {
		if seen[name] {
			t.Fatalf("doppelter Archivname: %q", name)
		}
		seen[name] = true
		if !strings.HasPrefix(name, "multi_20261214_143522") {
			t.Errorf("Archivname ohne Rotationszeitpunkt: %q", name)
		}
	}
}

// TestInvalidRotationRejected prüft die Fehlerbehandlung ungültiger
// Rotationskonfigurationen.
func TestInvalidRotationRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rot.log")
	cases := []Rotation{
		{Type: "size"},
		{Type: "daily", MaxFileSize: 1},
		{Type: "weekly"},
		{MaxFiles: 2},
	}
	for _, rot := range cases {
		if _, err := New(Options{File: path, Rotation: rot}); err == nil {
			t.Errorf("%+v: Fehler erwartet", rot)
		}
	}
}

// logArchives liefert die sortierten Archivdateien eines Verzeichnisses.
func logArchives(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), archiveSuffix) {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

func TestWriterSplitsLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "w.log")
	l, err := New(Options{Level: "info", File: path})
	if err != nil {
		t.Fatal(err)
	}
	w := l.Writer()
	if _, err := w.Write([]byte("erste")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(" zeile\nzweite\n")); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "erste zeile") {
		t.Fatalf("Zeilenpuffer falsch: %q", data)
	}
	if strings.Count(string(data), "[INFO]") != 2 {
		t.Fatalf("erwartet zwei Zeilen: %q", data)
	}
}
