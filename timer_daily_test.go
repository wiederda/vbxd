package vbxd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Die Tests in dieser Datei prüfen die tägliche zeitgesteuerte Ausführung aus
// "Arbeitsauftrag – VBXD Erweiterung der Timer-Implementierung.md":
// Auslösung zur festgelegten lokalen Uhrzeit, Unabhängigkeit vom Dienststart,
// getrennte Timer, Zeitumstellung und unverändertes Verhalten der
// Intervall-Timer. Die Zeitpläne für wöchentliche und monatliche Timer sowie
// die neuen Startfunktionen stehen in timer_calendar_test.go.

// TestNextDailyRun prüft die Zeitplanung ohne laufende Timer.
func TestNextDailyRun(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("Zeitzone nicht verfügbar: %v", err)
	}
	cases := []struct {
		name       string
		now        time.Time
		hour       int
		minute     int
		want       string
		alsoNextIn string
	}{
		{
			name: "vor der Uhrzeit: noch heute",
			now:  time.Date(2026, 6, 10, 5, 0, 0, 0, loc),
			hour: 6,
			want: "2026-06-10 06:00",
		},
		{
			name: "genau zur Uhrzeit: erst am Folgetag",
			now:  time.Date(2026, 6, 10, 6, 0, 0, 0, loc),
			hour: 6,
			want: "2026-06-11 06:00",
		},
		{
			name: "nach der Uhrzeit: keine verspätete Ausführung",
			now:  time.Date(2026, 6, 10, 7, 30, 0, 0, loc),
			hour: 6,
			want: "2026-06-11 06:00",
		},
		{
			name:   "Tageswechsel",
			now:    time.Date(2026, 6, 10, 23, 0, 0, 0, loc),
			hour:   0,
			minute: 30,
			want:   "2026-06-11 00:30",
		},
		{
			name: "Monats- und Jahreswechsel",
			now:  time.Date(2026, 12, 31, 23, 50, 0, 0, loc),
			hour: 6,
			want: "2027-01-01 06:00",
		},
		{
			// Sommerzeitbeginn: 02:30 existiert an diesem Tag nicht. Der Lauf
			// wird auf den nächstmöglichen Zeitpunkt verschoben.
			name:   "Sommerzeitbeginn: nicht existierende Uhrzeit",
			now:    time.Date(2026, 3, 28, 20, 0, 0, 0, loc),
			hour:   2,
			minute: 30,
			want:   "2026-03-29 03:30",
		},
		{
			// Winterzeitbeginn: 02:30 kommt doppelt vor. Es wird genau ein
			// Zeitpunkt gewählt; danach geht es am Folgetag weiter.
			name:       "Winterzeitbeginn: doppelte Uhrzeit",
			now:        time.Date(2026, 10, 25, 1, 0, 0, 0, loc),
			hour:       2,
			minute:     30,
			want:       "2026-10-25 02:30",
			alsoNextIn: "2026-10-26 02:30",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := nextDailyRun(tc.now, tc.hour, tc.minute, loc)
			if formatted := got.In(loc).Format("2006-01-02 15:04"); formatted != tc.want {
				t.Fatalf("nächster Lauf = %s, erwartet %s", formatted, tc.want)
			}
			if !got.After(tc.now) {
				t.Fatalf("Lauf %s liegt nicht nach %s", got, tc.now)
			}
			if tc.alsoNextIn != "" {
				again := nextDailyRun(got, tc.hour, tc.minute, loc)
				if formatted := again.In(loc).Format("2006-01-02 15:04"); formatted != tc.alsoNextIn {
					t.Fatalf("übernächster Lauf = %s, erwartet %s", formatted, tc.alsoNextIn)
				}
			}
		})
	}
}

// TestDailyTimerAPI prüft die Timerverwaltung für tägliche Timer.
func TestDailyTimerAPI(t *testing.T) {
	rt := newTimerRuntime(t)

	if err := rt.TimerStartDaily("daily", 6, 0); err != nil {
		t.Fatalf("TimerStartDaily: %v", err)
	}
	hour, minute, err := rt.TimerDaily("daily")
	if err != nil || hour != 6 || minute != 0 {
		t.Fatalf("TimerDaily = %d:%d, %v", hour, minute, err)
	}
	if !rt.TimerExists("daily") {
		t.Fatal("täglicher Timer existiert nicht")
	}
	if enabled, err := rt.TimerEnabled("daily"); err != nil || !enabled {
		t.Fatalf("TimerEnabled = %v, %v", enabled, err)
	}
	if _, err := rt.TimerInterval("daily"); err == nil {
		t.Fatal("täglicher Timer meldet ein Intervall")
	}
	if err := rt.TimerSetInterval("daily", time.Second); err == nil {
		t.Fatal("Intervall ließ sich für einen täglichen Timer setzen")
	}

	// Stop und erneuter Start behalten die Uhrzeit.
	if err := rt.TimerStop("daily"); err != nil {
		t.Fatalf("TimerStop: %v", err)
	}
	if enabled, _ := rt.TimerEnabled("daily"); enabled {
		t.Fatal("Timer ist nach Stop noch aktiv")
	}
	if err := rt.TimerStartDaily("daily", 12, 30); err != nil {
		t.Fatalf("erneuter Start: %v", err)
	}
	if hour, minute, _ := rt.TimerDaily("daily"); hour != 12 || minute != 30 {
		t.Fatalf("Uhrzeit nach Neustart = %d:%d", hour, minute)
	}

	// Ein Intervall-Timer ersetzt den Typ; danach ist keine Uhrzeit mehr da.
	if err := rt.TimerStart("daily", 50*time.Millisecond, false); err != nil {
		t.Fatalf("TimerStart: %v", err)
	}
	if _, _, err := rt.TimerDaily("daily"); err == nil {
		t.Fatal("Intervall-Timer meldet eine Uhrzeit")
	}

	// Ungültige Uhrzeiten werden abgelehnt.
	for _, tc := range []struct{ hour, minute int }{{24, 0}, {-1, 0}, {0, 60}, {0, -1}} {
		if err := rt.TimerStartDaily("falsch", tc.hour, tc.minute); err == nil {
			t.Fatalf("Uhrzeit %02d:%02d wurde angenommen", tc.hour, tc.minute)
		}
	}
	if err := rt.TimerStartDaily("", 6, 0); err == nil {
		t.Fatal("leerer Name wurde angenommen")
	}
}

// TestDailyTimerFires belegt: Zwei tägliche Timer werden unabhängig
// ausgelöst, jeder genau einmal.
func TestDailyTimerFires(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "daily.txt"))
	src := fmt.Sprintf(`
Sub OnStart()
    timer.StartDaily("frueh", "06:00")
    timer.StartDaily("spaet", "23:45")
End Sub

Sub OnStop()
    timer.StopAll()
End Sub

Sub OnTimer_frueh()
    file.AppendLine("%s", "frueh")
End Sub

Sub OnTimer_spaet()
    file.AppendLine("%s", "spaet")
End Sub
`, out, out)

	program := buildProgram(t, "#use timer\n"+src)
	cfg := testConfig()
	cfg.Name = "daily-fires"
	cfg.Program = program
	log := testLogger(t)
	defer log.Close()

	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	rt.nextDaily = func(now time.Time, hour, minute int) time.Time {
		if calls.Add(1) <= 2 {
			return now.Add(150 * time.Millisecond)
		}
		return now.AddDate(1, 0, 0)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	waitFor(t, 5*time.Second, func() bool {
		data, err := os.ReadFile(out)
		return err == nil && strings.Count(string(data), "frueh") == 1 && strings.Count(string(data), "spaet") == 1
	})
	// Auch nach weiterer Zeit entsteht kein zweiter Lauf.
	time.Sleep(400 * time.Millisecond)
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "frueh"); got != 1 {
		t.Fatalf("Timer 'frueh' lief %d-mal, erwartet 1", got)
	}
	if got := strings.Count(string(data), "spaet"); got != 1 {
		t.Fatalf("Timer 'spaet' lief %d-mal, erwartet 1", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

// TestDailyTimerKeepsIntervalTimersRunning belegt, dass ein wartender täglicher
// Timer die bestehenden Intervall-Timer nicht beeinträchtigt.
func TestDailyTimerKeepsIntervalTimersRunning(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "mixed.txt"))
	src := fmt.Sprintf(`
Sub OnStart()
    timer.Start("tick", 20)
    timer.StartDaily("daily", "06:00")
End Sub

Sub OnStop()
    timer.StopAll()
End Sub

Sub OnTimer_tick()
    file.AppendLine("%s", "tick")
End Sub

Sub OnTimer_daily()
    file.AppendLine("%s", "daily")
End Sub
`, out, out)

	program := buildProgram(t, "#use timer\n"+src)
	cfg := testConfig()
	cfg.Name = "daily-mixed"
	cfg.Program = program
	log := testLogger(t)
	defer log.Close()

	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	// Der tägliche Timer liegt weit in der Zukunft und darf nicht auslösen.
	rt.nextDaily = func(now time.Time, hour, minute int) time.Time {
		return now.AddDate(1, 0, 0)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	waitFor(t, 5*time.Second, func() bool {
		data, err := os.ReadFile(out)
		return err == nil && strings.Count(string(data), "tick") >= 3
	})
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "daily") {
		t.Fatal("täglicher Timer wurde vorzeitig ausgelöst")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

// TestDailyTimerShutdownReleasesResources prüft, dass ein wartender täglicher
// Timer das Herunterfahren nicht blockiert.
func TestDailyTimerShutdownReleasesResources(t *testing.T) {
	rt := newTimerRuntime(t)
	if err := rt.TimerStartDaily("daily", 6, 0); err != nil {
		t.Fatalf("TimerStartDaily: %v", err)
	}
	rt.stopAllTimers()
	done := make(chan struct{})
	go func() {
		rt.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("täglicher Timer wurde beim Stoppen nicht beendet")
	}
	if !rt.TimerExists("daily") {
		t.Fatal("Definition des täglichen Timers ging verloren")
	}
}
