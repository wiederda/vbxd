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

// Die Tests in dieser Datei prüfen die zusätzlichen Timer-Arten:
// timer.StartOnce (einmalig nach Verzögerung), timer.StartWeekly (wöchentlich
// an einem Wochentag) und timer.StartMonthly (monatlich an einem Monatstag).
// Dazu gehören Zeitplanberechnung, Laufzeit-API, End-to-End-Auslösung und
// sauberes Beenden.

func TestNextWeeklyRun(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("Zeitzone nicht verfügbar: %v", err)
	}
	cases := []struct {
		name    string
		now     time.Time
		weekday int
		hour    int
		minute  int
		want    string
	}{
		{
			name:    "vor dem Termin am selben Tag",
			now:     time.Date(2026, 6, 8, 7, 0, 0, 0, loc), // Montag
			weekday: 1, hour: 8,
			want: "2026-06-08 08:00",
		},
		{
			name:    "genau zum Termin: erst in der Folgewoche",
			now:     time.Date(2026, 6, 8, 8, 0, 0, 0, loc),
			weekday: 1, hour: 8,
			want: "2026-06-15 08:00",
		},
		{
			name:    "Termin bereits vorbei: nächster Wochentag",
			now:     time.Date(2026, 6, 10, 7, 0, 0, 0, loc), // Mittwoch
			weekday: 1, hour: 8,
			want: "2026-06-15 08:00",
		},
		{
			name:    "Wochenwechsel über Sonntag",
			now:     time.Date(2026, 6, 12, 9, 0, 0, 0, loc), // Freitag
			weekday: 7, hour: 8,
			want: "2026-06-14 08:00",
		},
		{
			name:    "Sonntag nach Termin: Folgesonntag",
			now:     time.Date(2026, 6, 14, 9, 0, 0, 0, loc),
			weekday: 7, hour: 8,
			want: "2026-06-21 08:00",
		},
		{
			name:    "Sommerzeitbeginn: nicht existierende Uhrzeit",
			now:     time.Date(2026, 3, 28, 20, 0, 0, 0, loc),
			weekday: 7, hour: 2, minute: 30,
			want: "2026-03-29 03:30",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := nextWeeklyRun(tc.now, tc.weekday, tc.hour, tc.minute, loc)
			if formatted := got.In(loc).Format("2006-01-02 15:04"); formatted != tc.want {
				t.Fatalf("nächster Lauf = %s, erwartet %s", formatted, tc.want)
			}
			if !got.After(tc.now) {
				t.Fatalf("Lauf %s liegt nicht nach %s", got, tc.now)
			}
		})
	}
}

func TestNextMonthlyRun(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("Zeitzone nicht verfügbar: %v", err)
	}
	cases := []struct {
		name   string
		now    time.Time
		day    int
		hour   int
		minute int
		want   string
	}{
		{
			name: "Tag bereits vorbei: Folgemonat",
			now:  time.Date(2026, 6, 10, 5, 0, 0, 0, loc),
			day:  1, hour: 6,
			want: "2026-07-01 06:00",
		},
		{
			name: "vor dem Tag im selben Monat",
			now:  time.Date(2026, 6, 10, 5, 0, 0, 0, loc),
			day:  15, hour: 6,
			want: "2026-06-15 06:00",
		},
		{
			name: "genau zum Termin: Folgemonat",
			now:  time.Date(2026, 6, 15, 6, 0, 0, 0, loc),
			day:  15, hour: 6,
			want: "2026-07-15 06:00",
		},
		{
			name: "31. überspringt Februar",
			now:  time.Date(2026, 1, 31, 7, 0, 0, 0, loc),
			day:  31, hour: 6,
			want: "2026-03-31 06:00",
		},
		{
			name: "31. fehlt im aktuellen Monat",
			now:  time.Date(2026, 2, 1, 5, 0, 0, 0, loc),
			day:  31, hour: 6,
			want: "2026-03-31 06:00",
		},
		{
			name: "30. überspringt Februar, nicht März",
			now:  time.Date(2026, 1, 31, 7, 0, 0, 0, loc),
			day:  30, hour: 6,
			want: "2026-03-30 06:00",
		},
		{
			name: "Jahreswechsel",
			now:  time.Date(2026, 12, 31, 7, 0, 0, 0, loc),
			day:  31, hour: 6,
			want: "2027-01-31 06:00",
		},
		{
			name: "Sommerzeitbeginn: nicht existierende Uhrzeit",
			now:  time.Date(2026, 3, 28, 20, 0, 0, 0, loc),
			day:  29, hour: 2, minute: 30,
			want: "2026-03-29 03:30",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := nextMonthlyRun(tc.now, tc.day, tc.hour, tc.minute, loc)
			if formatted := got.In(loc).Format("2006-01-02 15:04"); formatted != tc.want {
				t.Fatalf("nächster Lauf = %s, erwartet %s", formatted, tc.want)
			}
			if !got.After(tc.now) {
				t.Fatalf("Lauf %s liegt nicht nach %s", got, tc.now)
			}
		})
	}
}

// TestOnceWeeklyMonthlyTimerAPI prüft die Timerverwaltung für einmalige,
// wöchentliche und monatliche Timer ohne laufende Auslösung.
func TestOnceWeeklyMonthlyTimerAPI(t *testing.T) {
	rt := newTimerRuntime(t)

	// Einmalig: Definition, Intervall und automatisches Deaktivieren.
	if err := rt.TimerStartOnce("once", 25*time.Millisecond); err != nil {
		t.Fatalf("TimerStartOnce: %v", err)
	}
	if d, err := rt.TimerInterval("once"); err != nil || d != 25*time.Millisecond {
		t.Fatalf("TimerInterval(once) = %s, %v", d, err)
	}
	waitFor(t, time.Second, func() bool {
		ok, err := rt.TimerEnabled("once")
		return err == nil && !ok
	})
	if !rt.TimerExists("once") {
		t.Fatal("einmaliger Timer wurde nach der Auslösung entfernt")
	}
	if err := rt.TimerRestart("once"); err != nil {
		t.Fatalf("Restart(once): %v", err)
	}
	waitFor(t, time.Second, func() bool {
		ok, err := rt.TimerEnabled("once")
		return err == nil && !ok
	})

	// Wöchentlich.
	if err := rt.TimerStartWeekly("weekly", 1, 8, 0); err != nil {
		t.Fatalf("TimerStartWeekly: %v", err)
	}
	weekday, hour, minute, err := rt.TimerWeekly("weekly")
	if err != nil || weekday != 1 || hour != 8 || minute != 0 {
		t.Fatalf("TimerWeekly = %d %d:%d, %v", weekday, hour, minute, err)
	}
	if _, err := rt.TimerInterval("weekly"); err == nil {
		t.Fatal("wöchentlicher Timer meldet ein Intervall")
	}
	if err := rt.TimerSetInterval("weekly", time.Second); err == nil {
		t.Fatal("Intervall ließ sich für einen wöchentlichen Timer setzen")
	}
	if err := rt.TimerStop("weekly"); err != nil {
		t.Fatalf("TimerStop(weekly): %v", err)
	}
	if err := rt.TimerRestart("weekly"); err != nil {
		t.Fatalf("TimerRestart(weekly): %v", err)
	}
	if weekday, hour, minute, err := rt.TimerWeekly("weekly"); err != nil || weekday != 1 || hour != 8 || minute != 0 {
		t.Fatalf("Zeitplan nach Restart = %d %d:%d, %v", weekday, hour, minute, err)
	}

	// Monatlich.
	if err := rt.TimerStartMonthly("monthly", 1, 6, 0); err != nil {
		t.Fatalf("TimerStartMonthly: %v", err)
	}
	day, hour, minute, err := rt.TimerMonthly("monthly")
	if err != nil || day != 1 || hour != 6 || minute != 0 {
		t.Fatalf("TimerMonthly = %d %d:%d, %v", day, hour, minute, err)
	}
	if _, err := rt.TimerInterval("monthly"); err == nil {
		t.Fatal("monatlicher Timer meldet ein Intervall")
	}
	if err := rt.TimerSetInterval("monthly", time.Second); err == nil {
		t.Fatal("Intervall ließ sich für einen monatlichen Timer setzen")
	}

	// Erneuter Start mit anderem Typ ersetzt den Zeitplan.
	if err := rt.TimerStartWeekly("monthly", 7, 9, 30); err != nil {
		t.Fatalf("TimerStartWeekly (ersetzt monthly): %v", err)
	}
	if day, hour, minute, err := rt.TimerMonthly("monthly"); err == nil {
		t.Fatalf("ersetzter Timer liefert noch Monatsdaten: %d %d:%d", day, hour, minute)
	}
	if weekday, hour, minute, err := rt.TimerWeekly("monthly"); err != nil || weekday != 7 || hour != 9 || minute != 30 {
		t.Fatalf("TimerWeekly nach Ersetzen = %d %d:%d, %v", weekday, hour, minute, err)
	}

	// Ungültige Angaben werden abgelehnt.
	for _, weekday := range []int{0, -1, 8} {
		if err := rt.TimerStartWeekly("falsch", weekday, 8, 0); err == nil {
			t.Fatalf("Wochentag %d wurde angenommen", weekday)
		}
	}
	for _, day := range []int{0, -1, 32} {
		if err := rt.TimerStartMonthly("falsch", day, 6, 0); err == nil {
			t.Fatalf("Monatstag %d wurde angenommen", day)
		}
	}
	for _, tc := range []struct{ hour, minute int }{{24, 0}, {-1, 0}, {0, 60}, {0, -1}} {
		if err := rt.TimerStartDaily("falsch", tc.hour, tc.minute); err == nil {
			t.Fatalf("Uhrzeit %02d:%02d wurde angenommen", tc.hour, tc.minute)
		}
		if err := rt.TimerStartWeekly("falsch", 1, tc.hour, tc.minute); err == nil {
			t.Fatalf("wöchentlich: Uhrzeit %02d:%02d wurde angenommen", tc.hour, tc.minute)
		}
		if err := rt.TimerStartMonthly("falsch", 1, tc.hour, tc.minute); err == nil {
			t.Fatalf("monatlich: Uhrzeit %02d:%02d wurde angenommen", tc.hour, tc.minute)
		}
	}
	if err := rt.TimerStartWeekly("", 1, 8, 0); err == nil {
		t.Fatal("leerer Name (wöchentlich) wurde angenommen")
	}
	if err := rt.TimerStartMonthly("", 1, 6, 0); err == nil {
		t.Fatal("leerer Name (monatlich) wurde angenommen")
	}
	if err := rt.TimerStartOnce("", time.Second); err == nil {
		t.Fatal("leerer Name (einmalig) wurde angenommen")
	}
	if err := rt.TimerStartOnce("falsch", 0); err == nil {
		t.Fatal("Verzögerung 0 wurde angenommen")
	}
	if err := rt.TimerStartOnce("falsch", -time.Second); err == nil {
		t.Fatal("negative Verzögerung wurde angenommen")
	}
}

// TestOnceWeeklyMonthlyTimerFiresEndToEnd prüft die neuen Builtins aus VBX
// heraus bis zur tatsächlichen Auslösung.
func TestOnceWeeklyMonthlyTimerFiresEndToEnd(t *testing.T) {
	out := filepath.ToSlash(filepath.Join(t.TempDir(), "calendar.txt"))
	src := fmt.Sprintf(`
#use timer, file

Sub OnStart()
    timer.StartOnce("once", 80)
    timer.StartWeekly("weekly", "Montag", "08:00")
    timer.StartMonthly("monthly", 1, "06:00")
End Sub

Sub OnTimer_once()
    file.AppendLine("%s", "once")
End Sub

Sub OnTimer_weekly()
    file.AppendLine("%s", "weekly")
End Sub

Sub OnTimer_monthly()
    file.AppendLine("%s", "monthly")
End Sub

Sub OnStop()
    timer.StopAll()
End Sub
`, out, out, out)

	program := buildProgram(t, src)
	cfg := testConfig()
	cfg.Name = "calendar-fires"
	cfg.Program = program
	log := testLogger(t)
	defer log.Close()

	rt, err := NewRuntime(&cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	var weeklyCalls, monthlyCalls atomic.Int32
	rt.nextWeekly = func(now time.Time, weekday, hour, minute int) time.Time {
		if weeklyCalls.Add(1) == 1 {
			return now.Add(150 * time.Millisecond)
		}
		return now.AddDate(1, 0, 0)
	}
	rt.nextMonthly = func(now time.Time, day, hour, minute int) time.Time {
		if monthlyCalls.Add(1) == 1 {
			return now.Add(150 * time.Millisecond)
		}
		return now.AddDate(1, 0, 0)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	waitFor(t, 5*time.Second, func() bool {
		data, err := os.ReadFile(out)
		return err == nil &&
			strings.Count(string(data), "once") == 1 &&
			strings.Count(string(data), "weekly") == 1 &&
			strings.Count(string(data), "monthly") == 1
	})
	time.Sleep(350 * time.Millisecond)
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"once", "weekly", "monthly"} {
		if got := strings.Count(string(data), event); got != 1 {
			t.Fatalf("Timer '%s' lief %d-mal, erwartet 1 (%q)", event, got, data)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Shutdown(ctx, ReasonStop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}
