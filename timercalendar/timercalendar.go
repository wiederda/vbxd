// Package timercalendar berechnet aus den tatsächlich registrierten Timern
// eines VBXD-Dienstes die Kalendertage, an denen sie planmäßig ausgeführt
// werden.
//
// Die Pakettypen sind hostneutral und werden sowohl von der Runtime (als
// Momentaufnahme ihrer Timerverwaltung) als auch von der HTTP-API (für die
// Kalenderansicht unter /timer) verwendet. Es entsteht keine zweite
// Timerverwaltung: Die Momentaufnahme wird ausschließlich lesend aus der
// bestehenden Registrierung erzeugt.
//
// Die Berechnung ist bewusst auf Kalendertage beschränkt. Uhrzeiten dienen nur
// der Planung der tatsächlichen Auslösung; für die spätere Behandlung der
// Zeitumstellung bleibt die Zonenbehandlung an einer Stelle (loc) bündelbar.
package timercalendar

import (
	"sort"
	"strings"
	"time"
)

// Kind kennzeichnet die Art eines registrierten Timers.
type Kind string

const (
	// KindInterval ist ein wiederholter Intervall-Timer (timer.Start mit
	// oneShot = False).
	KindInterval Kind = "interval"
	// KindOnce ist ein einmaliger Timer (timer.StartOnce oder timer.Start mit
	// oneShot = True).
	KindOnce Kind = "once"
	// KindDaily ist ein täglicher Timer (timer.StartDaily).
	KindDaily Kind = "daily"
	// KindWeekly ist ein wöchentlicher Timer (timer.StartWeekly).
	KindWeekly Kind = "weekly"
	// KindMonthly ist ein monatlicher Timer (timer.StartMonthly).
	KindMonthly Kind = "monthly"
	// KindMonthlyWeekday ist ein monatlicher Wochentags-Timer
	// (timer.StartMonthlyWeekday).
	KindMonthlyWeekday Kind = "monthly_weekday"
)

// Timer ist eine Momentaufnahme eines registrierten Timers. Die Felder
// entsprechen der bestehenden Runtime-Registrierung; die öffentliche Timer-API
// bleibt unverändert.
type Timer struct {
	Name    string
	Enabled bool
	Kind    Kind

	// Interval und Anchor gelten für Intervall- und einmalige Timer. Anchor ist
	// der Zeitpunkt, an dem die aktuelle Auslöse-Schleife gestartet wurde; der
	// erste Lauf findet bei Anchor+Interval statt.
	Interval time.Duration
	Anchor   time.Time

	// Kalendergesteuerte Timer: lokale Uhrzeit und Datumsangaben.
	Hour    int
	Minute  int
	Weekday int // 1 = Montag ... 7 = Sonntag
	Day     int // 1 ... 31
	Nth     int // 1 ... 5 oder -1 ... -5
}

// SortedTimers liefert eine kopierte, stabil nach Namen sortierte Liste. Die
// Sortierung ist die Grundlage für die konsistente Farb- und Legendenordnung.
func SortedTimers(timers []Timer) []Timer {
	out := make([]Timer, len(timers))
	copy(out, timers)
	sort.SliceStable(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if li == lj {
			return out[i].Name < out[j].Name
		}
		return li < lj
	})
	return out
}

// Occurrences liefert für jeden Kalendertag im inklusiven Bereich von from bis
// to (jeweils als lokaler Kalendertag in loc) die Namen der Timer, die an
// diesem Tag planmäßig ausgeführt werden. Deaktivierte Timer haben keine
// geplanten Ausführungen und werden nicht aufgeführt. Timer ohne Ausführung im
// Bereich erscheinen in keinem Eintrag.
func Occurrences(timers []Timer, from, to time.Time, loc *time.Location) map[string][]string {
	if loc == nil {
		loc = time.Local
	}
	fromLocal := from.In(loc)
	toLocal := to.In(loc)
	fromDate := time.Date(fromLocal.Year(), fromLocal.Month(), fromLocal.Day(), 0, 0, 0, 0, loc)
	toDate := time.Date(toLocal.Year(), toLocal.Month(), toLocal.Day(), 0, 0, 0, 0, loc)
	if toDate.Before(fromDate) {
		return map[string][]string{}
	}

	sorted := SortedTimers(timers)
	occurrences := make(map[string][]string)
	for date := fromDate; !date.After(toDate); date = date.AddDate(0, 0, 1) {
		var names []string
		for _, timer := range sorted {
			if !timer.Enabled {
				continue
			}
			if occursOn(timer, date, loc) {
				names = append(names, timer.Name)
			}
		}
		if len(names) > 0 {
			occurrences[date.Format("2006-01-02")] = names
		}
	}
	return occurrences
}

// occursOn meldet, ob ein Timer am angegebenen lokalen Kalendertag
// planmäßig ausgeführt wird. date ist Mitternacht des Tages in loc.
func occursOn(timer Timer, date time.Time, loc *time.Location) bool {
	switch timer.Kind {
	case KindDaily:
		return true
	case KindWeekly:
		return weekdayMatches(timer.Weekday, date)
	case KindMonthly:
		return timer.Day >= 1 && timer.Day <= 31 && date.Day() == timer.Day
	case KindMonthlyWeekday:
		if timer.Nth == 0 || timer.Nth < -5 || timer.Nth > 5 {
			return false
		}
		if timer.Weekday < 1 || timer.Weekday > 7 {
			return false
		}
		day := MonthlyWeekdayDay(date.Year(), date.Month(), timer.Nth, timer.Weekday, loc)
		return day > 0 && date.Day() == day
	case KindOnce:
		if timer.Interval <= 0 || timer.Anchor.IsZero() {
			return false
		}
		return inDay(timer.Anchor.Add(timer.Interval), date, loc)
	case KindInterval:
		if timer.Interval <= 0 || timer.Anchor.IsZero() {
			return false
		}
		return intervalOccurs(timer.Anchor, timer.Interval, date, loc)
	default:
		return false
	}
}

// intervalOccurs meldet, ob ein wiederholter Intervall-Timer (erste Auslösung
// Anchor+Interval) irgendwann am angegebenen Kalendertag ausgelöst wird.
func intervalOccurs(anchor time.Time, interval time.Duration, date time.Time, loc *time.Location) bool {
	dayStart := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, loc)
	dayEnd := time.Date(date.Year(), date.Month(), date.Day()+1, 0, 0, 0, 0, loc)
	first := anchor.Add(interval)
	if !first.Before(dayEnd) {
		return false
	}
	if !first.Before(dayStart) {
		return true
	}
	// Es gibt mindestens einen Lauf vor dayStart. Der erste Lauf ab dayStart
	// wird über den Rest der seit Anchor verstrichenen Zeit bestimmt; dadurch
	// bleibt die Rechnung auch bei sehr kleinen Intervallen und großen
	// Zeiträumen ohne Schleife über einzelne Auslösungen.
	elapsed := dayStart.Sub(anchor)
	remainder := elapsed % interval
	next := dayStart
	if remainder != 0 {
		next = dayStart.Add(interval - remainder)
	}
	return next.Before(dayEnd)
}

// inDay meldet, ob der Zeitpunkt in den lokalen Kalendertag date fällt.
func inDay(at time.Time, date time.Time, loc *time.Location) bool {
	dayStart := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, loc)
	dayEnd := time.Date(date.Year(), date.Month(), date.Day()+1, 0, 0, 0, 0, loc)
	return !at.Before(dayStart) && at.Before(dayEnd)
}

// weekdayMatches vergleicht einen Wochentag im Format 1 = Montag bis
// 7 = Sonntag mit dem Wochentag des Kalendertags.
func weekdayMatches(weekday int, date time.Time) bool {
	if weekday < 1 || weekday > 7 {
		return false
	}
	target := time.Weekday(weekday % 7)
	return date.Weekday() == target
}

// MonthlyWeekdayDay liefert den Monatstag des n-ten Wochentags im angegebenen
// Monat oder 0, wenn es diesen Termin in dem Monat nicht gibt. nth > 0 zählt
// von vorn (1 = erster), nth < 0 von hinten (-1 = letzter). weekday gilt als
// 1 = Montag bis 7 = Sonntag.
func MonthlyWeekdayDay(year int, month time.Month, nth, weekday int, loc *time.Location) int {
	if nth == 0 || nth < -5 || nth > 5 || weekday < 1 || weekday > 7 {
		return 0
	}
	if loc == nil {
		loc = time.Local
	}
	// Go zählt Sonntag = 0 ... Samstag = 6; hier gilt Montag = 1 ... Sonntag = 7.
	target := time.Weekday(weekday % 7)
	first := time.Date(year, month, 1, 12, 0, 0, 0, loc).Weekday()
	offset := (int(target) - int(first) + 7) % 7
	firstDay := 1 + offset
	days := DaysInMonth(year, month, loc)
	if days < firstDay {
		return 0
	}
	if nth > 0 {
		day := firstDay + (nth-1)*7
		if day <= days {
			return day
		}
		return 0
	}
	lastDay := firstDay + ((days-firstDay)/7)*7
	day := lastDay + (nth+1)*7
	if day >= 1 {
		return day
	}
	return 0
}

// DaysInMonth liefert die Anzahl der Kalendertage eines Monats in loc.
func DaysInMonth(year int, month time.Month, loc *time.Location) int {
	if loc == nil {
		loc = time.Local
	}
	return time.Date(year, month+1, 0, 0, 0, 0, 0, loc).Day()
}
