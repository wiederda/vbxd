package api

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"vbxd/timercalendar"
)

// Die Ressourcen der Timer-Kalenderansicht sind in VBXD eingebettet und
// benötigen weder CDN noch VBXW.
//
//go:embed timer.html
var timerHTML string

//go:embed timer.css
var timerCSS string

//go:embed timer.js
var timerJS string

var germanMonths = [...]string{
	"Januar", "Februar", "März", "April", "Mai", "Juni",
	"Juli", "August", "September", "Oktober", "November", "Dezember",
}

var germanWeekdays = [...]string{
	"Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag", "Sonntag",
}

var germanWeekdayShort = [...]string{"Mo", "Di", "Mi", "Do", "Fr", "Sa", "So"}

// timerColorForIndex erzeugt eine deterministische, gut unterscheidbare Farbe.
// Der Goldene-Winkel-Abstand verteilt die Farbtöne auch bei vielen Timern
// gleichmäßig; gleiche Sortierpositionen erhalten über alle Ansichten hinweg
// dieselbe Farbe.
func timerColorForIndex(index int) string {
	hue := float64(index) * 137.508
	hue -= float64(int(hue/360)) * 360
	if hue < 0 {
		hue += 360
	}
	return fmt.Sprintf("hsl(%.1f, 62%%, 42%%)", hue)
}

func parseTimerYear(text string) (int, bool) {
	text = strings.TrimSpace(text)
	if len(text) != 4 {
		return 0, false
	}
	year, err := strconv.Atoi(text)
	if err != nil || year < 1 || year > 9999 {
		return 0, false
	}
	return year, true
}

func parseTimerMonth(text string) (time.Time, bool) {
	text = strings.TrimSpace(text)
	if len(text) != 7 {
		return time.Time{}, false
	}
	parsed, err := time.ParseInLocation("2006-01", text, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, time.Local), true
}

func formatTimerMonth(month time.Time) string {
	return month.Format("2006-01")
}

func formatGermanDate(date time.Time) string {
	return fmt.Sprintf("%d. %s %d", date.Day(), germanMonths[date.Month()-1], date.Year())
}

func formatDateKey(date time.Time) string {
	return date.Format("2006-01-02")
}

// serveTimer liefert die Kalenderübersicht der registrierten Timer. Die
// Ansicht ist ausschließlich lesend: Sie bezieht die Momentaufnahme aus der
// bestehenden Timerverwaltung der Runtime und startet oder verändert keine
// Timer. Die Route wurde bereits durch die gemeinsame Transportprüfung
// (OnAccess), die Methodenprüfung und die Aktivierungsprüfung geführt; die
// API-Authentifizierung und api.permissions.read gelten für sie ausdrücklich
// nicht.
func (s *Server) serveTimer(w http.ResponseWriter, r *http.Request) {
	snapshot := []timercalendar.Timer{}
	if s.cfg.TimerCalendar != nil {
		snapshot = s.cfg.TimerCalendar()
	}
	sorted := timercalendar.SortedTimers(snapshot)
	colors := make(map[string]string, len(sorted))
	for i, timer := range sorted {
		colors[timer.Name] = timerColorForIndex(i)
	}

	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	now = now.In(time.Local)

	query := r.URL.Query()
	view := strings.TrimSpace(query.Get("view"))
	switch view {
	case "3", "6", "9", "all":
	default:
		view = "3"
	}
	yearParam, hasYear := parseTimerYear(query.Get("year"))
	startParam, hasStart := parseTimerMonth(query.Get("start"))

	anchor := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	if hasStart {
		anchor = startParam
	}

	var (
		rangeStart   time.Time
		rangeEnd     time.Time
		rangeLabel   string
		prevURL      string
		nextURL      string
		monthList    []time.Time
		selectedYear int
	)
	if view == "all" {
		selectedYear = now.Year()
		if hasYear {
			selectedYear = yearParam
		} else if hasStart {
			selectedYear = startParam.Year()
		}
		rangeStart = time.Date(selectedYear, time.January, 1, 0, 0, 0, 0, time.Local)
		rangeEnd = time.Date(selectedYear, time.December, 31, 0, 0, 0, 0, time.Local)
		rangeLabel = fmt.Sprintf("Kalenderjahr %d", selectedYear)
		prevURL = fmt.Sprintf("%s?view=all&year=%d", TimerPath, selectedYear-1)
		nextURL = fmt.Sprintf("%s?view=all&year=%d", TimerPath, selectedYear+1)
		for i := 0; i < 12; i++ {
			monthList = append(monthList, time.Date(selectedYear, time.Month(i+1), 1, 0, 0, 0, 0, time.Local))
		}
	} else {
		months, _ := strconv.Atoi(view)
		rangeStart = anchor
		rangeEnd = anchor.AddDate(0, months, 0).AddDate(0, 0, -1)
		for i := 0; i < months; i++ {
			monthList = append(monthList, time.Date(anchor.Year(), anchor.Month()+time.Month(i), 1, 0, 0, 0, 0, time.Local))
		}
		rangeLabel = formatGermanDate(rangeStart) + " – " + formatGermanDate(rangeEnd)
		prevAnchor := anchor.AddDate(0, -months, 0)
		nextAnchor := anchor.AddDate(0, months, 0)
		prevURL = fmt.Sprintf("%s?view=%s&start=%s", TimerPath, view, formatTimerMonth(prevAnchor))
		nextURL = fmt.Sprintf("%s?view=%s&start=%s", TimerPath, view, formatTimerMonth(nextAnchor))
	}

	occurrences := timercalendar.Occurrences(snapshot, rangeStart, rangeEnd, time.Local)

	// Sichtbare Timer für Legende und Markierungen: nur Timer mit mindestens
	// einem geplanten Lauf im angezeigten Zeitraum.
	visible := make(map[string]bool)
	for _, names := range occurrences {
		for _, name := range names {
			visible[name] = true
		}
	}

	var content strings.Builder
	content.WriteString(`<header class="topbar"><div class="topbar-inner">`)
	content.WriteString(`<a class="brand" href="/timer" aria-label="VBXD Timer-Kalender">VBXD</a>`)
	content.WriteString(`<span class="topbar-title">Timer-Kalender</span>`)
	content.WriteString(`</div></header>`)
	content.WriteString(`<main class="page">`)
	content.WriteString(`<section class="heading"><h1>Timer-Kalender</h1>`)
	content.WriteString(`<p>Geplante Ausführungstage der in diesem Dienst registrierten Timer. Klicken Sie auf einen Kalendertag, um die Timer dieses Tages anzuzeigen.</p></section>`)

	// Steuerung: Zeitraum-Auswahl, Jahresauswahl bei „Alle“ und Navigation.
	content.WriteString(`<form class="controls" id="timer-controls" method="get" action="/timer">`)
	content.WriteString(`<label class="control-field"><span>Zeitraum</span><select id="view-select" name="view">`)
	for _, option := range []struct{ value, label string }{{"3", "3 Monate"}, {"6", "6 Monate"}, {"9", "9 Monate"}, {"all", "Alle"}} {
		selected := ""
		if option.value == view {
			selected = " selected"
		}
		content.WriteString(`<option value="` + option.value + `"` + selected + `>` + option.label + `</option>`)
	}
	content.WriteString(`</select></label>`)
	if view == "all" {
		content.WriteString(`<label class="control-field"><span>Kalenderjahr</span><select id="year-select" name="year">`)
		firstYear, lastYear := now.Year()-50, now.Year()+50
		if selectedYear < firstYear {
			firstYear = selectedYear
		}
		if selectedYear > lastYear {
			lastYear = selectedYear
		}
		for year := firstYear; year <= lastYear; year++ {
			selected := ""
			if year == selectedYear {
				selected = " selected"
			}
			content.WriteString(fmt.Sprintf(`<option value="%d"%s>%d</option>`, year, selected, year))
		}
		content.WriteString(`</select></label>`)
	}
	hiddenStart := formatTimerMonth(anchor)
	if view == "all" {
		hiddenStart = fmt.Sprintf("%04d-01", selectedYear)
	}
	content.WriteString(`<input type="hidden" name="start" value="` + html.EscapeString(hiddenStart) + `">`)
	content.WriteString(`<button class="apply-button" type="submit">Anzeigen</button>`)
	content.WriteString(`<div class="navigation">`)
	content.WriteString(`<a class="nav-link" id="nav-prev" href="` + html.EscapeString(prevURL) + `" aria-label="Vorheriger Zeitraum">← Zurück</a>`)
	content.WriteString(`<span class="range-label">` + html.EscapeString(rangeLabel) + `</span>`)
	content.WriteString(`<a class="nav-link" id="nav-next" href="` + html.EscapeString(nextURL) + `" aria-label="Nächster Zeitraum">Vorwärts →</a>`)
	content.WriteString(`</div></form>`)

	// Legende: stabile Zuordnung Farbe -> Timername. Timer ohne Ausführung im
	// angezeigten Zeitraum erscheinen nicht als Kalenderereignis und werden
	// daher auch nicht in der Legende aufgeführt.
	content.WriteString(`<section class="legend" aria-label="Legende">`)
	legendCount := 0
	for _, timer := range sorted {
		if !visible[timer.Name] {
			continue
		}
		legendCount++
		content.WriteString(`<span class="legend-item" data-timer="` + html.EscapeString(timer.Name) + `">`)
		content.WriteString(`<span class="swatch" style="background-color:` + html.EscapeString(colors[timer.Name]) + `" aria-hidden="true"></span>`)
		content.WriteString(`<span class="legend-name">` + html.EscapeString(timer.Name) + `</span></span>`)
	}
	if legendCount == 0 {
		content.WriteString(`<span class="legend-empty">Keine Timer im angezeigten Zeitraum.</span>`)
	}
	content.WriteString(`</section>`)

	// Monatsansichten nebeneinander mit automatischem Umbruch; Wochen beginnen
	// am Montag.
	content.WriteString(`<section class="months" aria-label="Kalender">`)
	for _, monthStart := range monthList {
		content.WriteString(`<article class="month" data-month="` + monthStart.Format("2006-01") + `">`)
		content.WriteString(`<h2>` + germanMonths[monthStart.Month()-1] + ` ` + strconv.Itoa(monthStart.Year()) + `</h2>`)
		content.WriteString(`<div class="weekdays">`)
		for i, name := range germanWeekdayShort {
			content.WriteString(`<span class="weekday" title="` + germanWeekdays[i] + `">` + name + `</span>`)
		}
		content.WriteString(`</div><div class="days">`)
		// Go zählt Sonntag = 0; die Woche beginnt hier am Montag.
		offset := (int(monthStart.Weekday()) + 6) % 7
		for i := 0; i < offset; i++ {
			content.WriteString(`<span class="day blank" aria-hidden="true"></span>`)
		}
		days := timercalendar.DaysInMonth(monthStart.Year(), monthStart.Month(), time.Local)
		firstMonthDay := time.Date(monthStart.Year(), monthStart.Month(), 1, 0, 0, 0, 0, time.Local)
		for day := 1; day <= days; day++ {
			date := firstMonthDay.AddDate(0, 0, day-1)
			key := formatDateKey(date)
			names := occurrences[key]
			class := "day"
			if len(names) > 0 {
				class += " has-timers"
			}
			content.WriteString(`<button type="button" class="` + class + `" data-date="` + key + `" aria-label="` + html.EscapeString(formatGermanDate(date)) + `">`)
			content.WriteString(`<span class="day-number">` + strconv.Itoa(day) + `</span>`)
			if len(names) > 0 {
				content.WriteString(`<span class="markers">`)
				for _, name := range names {
					content.WriteString(`<span class="marker" style="background-color:` + html.EscapeString(colors[name]) + `" aria-hidden="true"></span>`)
				}
				content.WriteString(`</span>`)
			}
			content.WriteString(`</button>`)
		}
		// Jeder Monat wird auf sechs Kalenderwochen aufgefüllt, damit die
		// Monatskästen unabhängig von Monatslänge und Wochentag gleich hoch
		// bleiben.
		for cells := offset + days; cells < 42; cells++ {
			content.WriteString(`<span class="day blank" aria-hidden="true"></span>`)
		}
		content.WriteString(`</div></article>`)
	}
	content.WriteString(`</section>`)

	// Tagesdetails: Nur die Timernamen, bewusst ohne Uhrzeiten. Die Auswahl
	// wird per JavaScript aus den eingebetteten Kalenderdaten gefüllt.
	content.WriteString(`<section class="day-details" id="day-details" aria-live="polite" hidden>`)
	content.WriteString(`<div class="day-details-head"><h2 id="day-details-title">Tagesdetails</h2>`)
	content.WriteString(`<button type="button" class="close-button" id="day-details-close" aria-label="Tagesdetails schließen">×</button></div>`)
	content.WriteString(`<ul class="day-details-list" id="day-details-list"></ul></section>`)
	content.WriteString(`</main>`)

	dataJSON, err := json.Marshal(occurrences)
	if err != nil {
		http.Error(w, "Timer-Kalender konnte nicht erstellt werden", http.StatusInternalServerError)
		return
	}

	page := strings.Replace(timerHTML, "/*__TIMER_CSS__*/", timerCSS, 1)
	page = strings.Replace(page, "__TIMER_CONTENT__", content.String(), 1)
	page = strings.Replace(page, "__TIMER_DATA__", string(dataJSON), 1)
	page = strings.Replace(page, "/*__TIMER_JS__*/", timerJS, 1)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(page))
	}
}
