// Package values reads the values that a caller writes: dates, durations,
// priorities, relation kinds and label titles.
package values

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	dayStartHour = 9
	eveningHour  = 21
	layoutOut    = "2006-01-02T15:04:05.999999-07:00"
	zeroDate     = "0001-01-01T00:00:00Z"
)

var (
	durationForm = regexp.MustCompile(`(?i)^\s*(\d+)\s*([smhdw])\s*$`)
	unitSeconds  = map[string]int64{"s": 1, "m": 60, "h": 3600, "d": 86400, "w": 604800}

	// ISO 8601 forms with and without an offset. time.Parse also accepts a
	// fraction after the seconds.
	zonedLayouts = []string{
		"2006-01-02T15:04:05Z07:00", "2006-01-02T15:04Z07:00",
		"2006-01-02 15:04:05Z07:00", "2006-01-02 15:04Z07:00",
		"2006-01-02T15:04:05Z0700", "2006-01-02 15:04:05Z0700",
	}
	naiveLayouts = []string{
		"2006-01-02T15:04:05", "2006-01-02T15:04",
		"2006-01-02 15:04:05", "2006-01-02 15:04",
	}
)

// ParseDuration turns "30m", "2h", "1d" or "1w" into seconds.
func ParseDuration(text string) (int64, error) {
	m := durationForm.FindStringSubmatch(text)
	if m == nil {
		return 0, fmt.Errorf("cannot read duration %q: use forms like 30m, 2h, 1d, 1w", text)
	}
	unit := unitSeconds[strings.ToLower(m[2])]
	n, err := strconv.ParseInt(m[1], 10, 64)
	// The bound keeps the result inside what time.Duration can add.
	if err != nil || n > int64(1<<62/time.Second)/unit {
		return 0, fmt.Errorf("duration %q is too long", text)
	}
	return n * unit, nil
}

// FormatDateTime writes t with a numeric offset, "+00:00" for UTC.
func FormatDateTime(t time.Time) string { return t.Format(layoutOut) }

// ParseDateTime reads the value of a due, start, end or reminder date. A date
// without a time is 09:00 in zone, as are "today" and "tomorrow"; "tonight" is
// 21:00. "+N<unit>" counts from now and is never before it: seconds, minutes
// and hours as time that passes, days and weeks on the wall clock of zone.
func ParseDateTime(text string, now time.Time, zone *time.Location) (time.Time, error) {
	text = strings.TrimSpace(text)
	local := now.In(zone)
	y, mon, d := local.Date()
	switch lower := strings.ToLower(text); {
	case lower == "":
		return time.Time{}, fmt.Errorf("empty date")
	case lower == "today":
		return time.Date(y, mon, d, dayStartHour, 0, 0, 0, zone), nil
	case lower == "tonight":
		return time.Date(y, mon, d, eveningHour, 0, 0, 0, zone), nil
	case lower == "tomorrow":
		return time.Date(y, mon, d+1, dayStartHour, 0, 0, 0, zone), nil
	case strings.HasPrefix(lower, "+"):
		seconds, err := ParseDuration(lower[1:])
		if err != nil {
			return time.Time{}, err
		}
		if !namesADay(lower) {
			return local.Add(time.Duration(seconds) * time.Second), nil
		}
		h, min, sec := local.Clock()
		t := first(time.Date(y, mon, d, h, min, sec+int(seconds), local.Nanosecond(), zone))
		// No days at all, in a repeated hour, would give the hour before now.
		if t.Before(now) {
			return local, nil
		}
		return t, nil
	}
	if day, err := time.ParseInLocation(time.DateOnly, text, zone); err == nil {
		return time.Date(day.Year(), day.Month(), day.Day(), dayStartHour, 0, 0, 0, zone), nil
	}
	if t, ok := parseISO(text, zone); ok {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("cannot read date %q: use ISO-8601, e.g. 2026-08-01 or 2026-08-01T09:00:00+02:00", text)
}

// first returns the earlier instant when a change of the offset, the end of
// summer time for one, repeats the wall clock of t.
func first(t time.Time) time.Time {
	start, _ := t.ZoneBounds()
	if start.IsZero() {
		return t
	}
	_, offset := t.Zone()
	_, previous := start.Add(-time.Nanosecond).Zone()
	// Before the change, the same wall clock stands this much earlier.
	if earlier := t.Add(time.Duration(offset-previous) * time.Second); earlier.Before(start) {
		return earlier
	}
	return t
}

// parseISO reads a timestamp; one without an offset belongs to zone.
func parseISO(text string, zone *time.Location) (time.Time, bool) {
	for _, layout := range zonedLayouts {
		if t, err := time.Parse(layout, text); err == nil {
			return t, true
		}
	}
	for _, layout := range naiveLayouts {
		if t, err := time.ParseInLocation(layout, text, zone); err == nil {
			return first(t), true
		}
	}
	return time.Time{}, false
}

// namesADay reports whether text names a whole day and not an instant.
func namesADay(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	switch lower {
	case "today", "tonight", "tomorrow":
		return true
	}
	if strings.HasPrefix(lower, "+") {
		return strings.HasSuffix(lower, "d") || strings.HasSuffix(lower, "w")
	}
	_, err := time.Parse(time.DateOnly, lower)
	return err == nil
}

// DueBeforeBound is the bound of the filter `due_date < bound`. A value that
// names a day includes that whole day.
func DueBeforeBound(text string, now time.Time, zone *time.Location) (time.Time, error) {
	t, err := ParseDateTime(text, now, zone)
	if err != nil || !namesADay(text) {
		return t, err
	}
	y, mon, d := t.In(zone).Date()
	return time.Date(y, mon, d+1, 0, 0, 0, 0, zone), nil
}

// RenderDate returns a date from Vikunja, or "" when it means no date.
func RenderDate(value string) string {
	if value == zeroDate {
		return ""
	}
	return value
}

// DaysSince counts whole days from value to now, never below 0. A value without
// an offset is UTC; one that cannot be read counts as 0.
func DaysSince(value string, now time.Time) int {
	text := strings.TrimSpace(value)
	if text == "" || text == zeroDate {
		return 0
	}
	then, ok := parseISO(text, time.UTC)
	if !ok {
		day, err := time.Parse(time.DateOnly, text)
		if err != nil {
			return 0
		}
		then = day
	}
	return max(0, int(now.Sub(then)/(24*time.Hour)))
}
