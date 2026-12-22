package timercalendar

import (
	"reflect"
	"testing"
	"time"
)

func dateLoc(year int, month time.Month, day int, loc *time.Location) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, loc)
}

func TestSortedTimersAndColorsOrderDeterministic(t *testing.T) {
	timers := []Timer{
		{Name: "zeta", Enabled: true, Kind: KindDaily},
		{Name: "Alpha", Enabled: true, Kind: KindDaily},
		{Name: "alpha", Enabled: true, Kind: KindDaily},
		{Name: "mitte", Enabled: true, Kind: KindDaily},
	}
	got := SortedTimers(timers)
	want := []string{"Alpha", "alpha", "mitte", "zeta"}
	var names []string
	for _, timer := range got {
		names = append(names, timer.Name)
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("SortedTimers = %v, erwartet %v", names, want)
	}
	// SortedTimers darf die Eingabe nicht verändern.
	if timers[0].Name != "zeta" {
		t.Fatalf("Eingabe wurde verändert: %v", timers)
	}
}

func TestOccurrencesDailyAndWeeklyAcrossYearBoundary(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("Zeitzone nicht verfügbar: %v", err)
	}
	timers := []Timer{
		{Name: "daily", Enabled: true, Kind: KindDaily, Hour: 6},
		{Name: "monday", Enabled: true, Kind: KindWeekly, Weekday: 1, Hour: 8},
	}
	occ := Occurrences(timers, dateLoc(2026, 12, 30, loc), dateLoc(2027, 1, 4, loc), loc)

	for _, key := range []string{"2026-12-30", "2026-12-31", "2027-01-01", "2027-01-02", "2027-01-03", "2027-01-04"} {
		if got := occ[key]; len(got) == 0 || got[0] != "daily" {
			t.Errorf("%s: daily fehlt (%v)", key, got)
		}
	}
	for _, key := range []string{"2026-12-30", "2026-12-31", "2027-01-01", "2027-01-02", "2027-01-03"} {
		if contains(occ[key], "monday") {
			t.Errorf("%s: Montagstimer erscheint fälschlich (%v)", key, occ[key])
		}
	}
	if !contains(occ["2027-01-04"], "monday") {
		t.Errorf("2027-01-04: Montagstimer fehlt (%v)", occ["2027-01-04"])
	}
	if got := occ["2027-01-04"]; !reflect.DeepEqual(got, []string{"daily", "monday"}) {
		t.Errorf("Sortierung am 2027-01-04 = %v", got)
	}
}

func TestOccurrencesMonthlySkipsMissingDays(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("Zeitzone nicht verfügbar: %v", err)
	}
	timers := []Timer{
		{Name: "day31", Enabled: true, Kind: KindMonthly, Day: 31, Hour: 6},
	}
	occ := Occurrences(timers, dateLoc(2027, 1, 1, loc), dateLoc(2027, 4, 30, loc), loc)

	for key, names := range occ {
		if len(names) != 1 || names[0] != "day31" {
			t.Fatalf("unerwarteter Eintrag %s: %v", key, names)
		}
	}
	for _, want := range []string{"2027-01-31", "2027-03-31", "2027-03-30"}[:2] {
		if !contains(occ[want], "day31") {
			t.Errorf("%s fehlt", want)
		}
	}
	if contains(occ["2027-02-28"], "day31") || contains(occ["2027-04-30"], "day31") {
		t.Errorf("nicht existierender 31. wurde markiert: %v", occ)
	}
	if contains(occ["2027-03-30"], "day31") {
		t.Errorf("30. März wurde fälschlich als 31. markiert")
	}
	if len(occ) != 2 {
		t.Errorf("Anzahl Monatstage = %d, erwartet 2 (%v)", len(occ), occ)
	}
}

func TestOccurrencesMonthlyWeekdaySkipsMissingPositions(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("Zeitzone nicht verfügbar: %v", err)
	}
	timers := []Timer{
		{Name: "first-sunday", Enabled: true, Kind: KindMonthlyWeekday, Nth: 1, Weekday: 7, Hour: 8},
		{Name: "last-friday", Enabled: true, Kind: KindMonthlyWeekday, Nth: -1, Weekday: 5, Hour: 22},
		{Name: "fifth-friday", Enabled: true, Kind: KindMonthlyWeekday, Nth: 5, Weekday: 5, Hour: 6},
	}
	occ := Occurrences(timers, dateLoc(2026, 1, 1, loc), dateLoc(2026, 12, 31, loc), loc)

	if !contains(occ["2026-06-07"], "first-sunday") {
		t.Errorf("erster Sonntag im Juni fehlt")
	}
	if !contains(occ["2026-06-26"], "last-friday") {
		t.Errorf("letzter Freitag im Juni fehlt")
	}
	if contains(occ["2026-06-27"], "last-friday") {
		t.Errorf("27. Juni ist nicht der letzte Freitag")
	}
	if contains(occ["2026-06-30"], "fifth-friday") {
		t.Errorf("Juni 2026 hat keinen fünften Freitag")
	}
	if !contains(occ["2026-07-31"], "fifth-friday") {
		t.Errorf("fünfter Freitag im Juli fehlt")
	}
	// Ungültige Termine liefern keine Ausführungen.
	invalid := []Timer{
		{Name: "zero", Enabled: true, Kind: KindMonthlyWeekday, Nth: 0, Weekday: 1},
		{Name: "fifth-in-june", Enabled: true, Kind: KindMonthlyWeekday, Nth: 5, Weekday: 5},
	}
	occJune := Occurrences(invalid[:1], dateLoc(2026, 6, 1, loc), dateLoc(2026, 6, 30, loc), loc)
	if len(occJune) != 0 {
		t.Errorf("Nth=0 wurde markiert: %v", occJune)
	}
	occJune = Occurrences(invalid[1:], dateLoc(2026, 6, 1, loc), dateLoc(2026, 6, 30, loc), loc)
	if len(occJune) != 0 {
		t.Errorf("fünfter Freitag im Juni wurde markiert: %v", occJune)
	}
}

func TestOccurrencesIntervalAndOnce(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("Zeitzone nicht verfügbar: %v", err)
	}
	// Wiederholung im 24-Stunden-Abstand ab 10.06.2026 12:00 -> erste
	// Ausführung am 11.06.2026 12:00, danach täglich.
	anchor := time.Date(2026, 6, 10, 12, 0, 0, 0, loc)
	timers := []Timer{
		{Name: "every24h", Enabled: true, Kind: KindInterval, Interval: 24 * time.Hour, Anchor: anchor},
	}
	occ := Occurrences(timers, dateLoc(2026, 6, 9, loc), dateLoc(2026, 6, 13, loc), loc)
	if len(occ) != 3 {
		t.Fatalf("24h-Intervall: %v", occ)
	}
	for _, key := range []string{"2026-06-10", "2026-06-09"} {
		if occ[key] != nil {
			t.Errorf("%s darf vor der ersten Ausführung nicht markiert sein: %v", key, occ[key])
		}
	}
	for _, key := range []string{"2026-06-11", "2026-06-12", "2026-06-13"} {
		if !contains(occ[key], "every24h") {
			t.Errorf("%s fehlt (%v)", key, occ[key])
		}
	}

	// Kurzes Intervall: mindestens eine Ausführung pro Tag ab dem Starttag,
	// aber keine rückwirkenden Tage vor dem Bezugspunkt.
	short := []Timer{
		{Name: "short", Enabled: true, Kind: KindInterval, Interval: 6 * time.Hour, Anchor: anchor},
	}
	occ = Occurrences(short, dateLoc(2026, 6, 9, loc), dateLoc(2026, 6, 12, loc), loc)
	if occ["2026-06-09"] != nil {
		t.Errorf("Tag vor dem Anchor wurde markiert: %v", occ["2026-06-09"])
	}
	for _, key := range []string{"2026-06-10", "2026-06-11", "2026-06-12"} {
		if !contains(occ[key], "short") {
			t.Errorf("%s fehlt beim kurzen Intervall", key)
		}
	}

	// Einmaliger Timer über den Jahreswechsel.
	onceAnchor := time.Date(2026, 12, 31, 23, 0, 0, 0, loc)
	once := []Timer{
		{Name: "once", Enabled: true, Kind: KindOnce, Interval: 2 * time.Hour, Anchor: onceAnchor},
	}
	occ = Occurrences(once, dateLoc(2026, 12, 31, loc), dateLoc(2027, 1, 1, loc), loc)
	if occ["2026-12-31"] != nil {
		t.Errorf("einmaliger Timer am Starttag fälschlich markiert")
	}
	if !contains(occ["2027-01-01"], "once") {
		t.Errorf("einmaliger Timer am Folgetag fehlt: %v", occ)
	}
}

func TestOccurrencesFiltersDisabledAndEmptyRange(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("Zeitzone nicht verfügbar: %v", err)
	}
	anchor := time.Date(2026, 6, 10, 12, 0, 0, 0, loc)
	timers := []Timer{
		{Name: "active", Enabled: true, Kind: KindDaily},
		{Name: "disabled", Enabled: false, Kind: KindDaily},
		{Name: "disabled-interval", Enabled: false, Kind: KindInterval, Interval: time.Hour, Anchor: anchor},
	}
	occ := Occurrences(timers, dateLoc(2026, 6, 10, loc), dateLoc(2026, 6, 10, loc), loc)
	got := occ["2026-06-10"]
	if !reflect.DeepEqual(got, []string{"active"}) {
		t.Fatalf("aktive Timer = %v", got)
	}
	empty := Occurrences(timers, dateLoc(2026, 6, 11, loc), dateLoc(2026, 6, 10, loc), loc)
	if len(empty) != 0 {
		t.Fatalf("umgekehrter Bereich lieferte Einträge: %v", empty)
	}
}

func TestOccurrencesMultipleTimersSameDay(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("Zeitzone nicht verfügbar: %v", err)
	}
	timers := []Timer{
		{Name: "zeta", Enabled: true, Kind: KindDaily},
		{Name: "alpha", Enabled: true, Kind: KindDaily},
		{Name: "weekly", Enabled: true, Kind: KindWeekly, Weekday: 3}, // Mittwoch
	}
	// 10.06.2026 ist ein Mittwoch.
	occ := Occurrences(timers, dateLoc(2026, 6, 10, loc), dateLoc(2026, 6, 10, loc), loc)
	want := []string{"alpha", "weekly", "zeta"}
	if !reflect.DeepEqual(occ["2026-06-10"], want) {
		t.Fatalf("mehrere Timer am selben Tag = %v, erwartet %v", occ["2026-06-10"], want)
	}
}

func TestMonthlyWeekdayDayAndDaysInMonth(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("Zeitzone nicht verfügbar: %v", err)
	}
	if got := DaysInMonth(2026, time.February, loc); got != 28 {
		t.Fatalf("Februar 2026 = %d Tage", got)
	}
	if got := DaysInMonth(2028, time.February, loc); got != 29 {
		t.Fatalf("Februar 2028 (Schaltjahr) = %d Tage", got)
	}
	cases := []struct {
		year, month, nth, weekday, want int
	}{
		{2026, 6, 1, 7, 7},   // erster Sonntag
		{2026, 6, -1, 5, 26}, // letzter Freitag
		{2026, 6, 5, 5, 0},   // kein fünfter Freitag
		{2026, 7, 5, 5, 31},  // fünfter Freitag
		{2026, 6, -5, 5, 0},  // kein fünftletzter Freitag? Juni hat 4 Freitage
		{2026, 6, 0, 1, 0},   // ungültig
		{2026, 6, 1, 8, 0},   // ungültiger Wochentag
	}
	for _, tc := range cases {
		got := MonthlyWeekdayDay(tc.year, time.Month(tc.month), tc.nth, tc.weekday, loc)
		if got != tc.want {
			t.Errorf("MonthlyWeekdayDay(%d, %d, %d, %d) = %d, erwartet %d",
				tc.year, tc.month, tc.nth, tc.weekday, got, tc.want)
		}
	}
}

func contains(list []string, needle string) bool {
	for _, item := range list {
		if item == needle {
			return true
		}
	}
	return false
}
