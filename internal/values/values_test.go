package values_test

import (
	"encoding/json"
	"os"
	"testing"
	"time"
	_ "time/tzdata"
	"unicode/utf8"

	"github.com/mikomiel/vikunja-agent-mcp/internal/values"
)

type testCase struct {
	Name  string          `json:"name"`
	In    input           `json:"in"`
	Out   json.RawMessage `json:"out"`
	Error bool            `json:"error"`
}

type input struct {
	Value      json.RawMessage `json:"value"`
	Title      string          `json:"title"`
	Now        time.Time       `json:"now"`
	TZ         string          `json:"tz"`
	Severities map[string]int  `json:"severities"`
}

// text is the argument as the caller sent it: a string, or the literal of
// another JSON value.
func (in input) text(t *testing.T) string {
	t.Helper()
	var s string
	if string(in.Value) == "null" {
		return ""
	}
	if json.Unmarshal(in.Value, &s) != nil {
		return string(in.Value)
	}
	return s
}

func (in input) zone(t *testing.T) *time.Location {
	t.Helper()
	zone, err := time.LoadLocation(in.TZ)
	if err != nil {
		t.Fatal(err)
	}
	return zone
}

func ops(t *testing.T) map[string]func(*testing.T, input) (any, error) {
	t.Helper()
	formatted := func(v time.Time, err error) (any, error) { return values.FormatDateTime(v), err }
	return map[string]func(*testing.T, input) (any, error){
		"parse_duration": func(t *testing.T, in input) (any, error) {
			return values.ParseDuration(in.text(t))
		},
		"parse_datetime": func(t *testing.T, in input) (any, error) {
			return formatted(values.ParseDateTime(in.text(t), in.Now, in.zone(t)))
		},
		"due_before_bound": func(t *testing.T, in input) (any, error) {
			return formatted(values.DueBeforeBound(in.text(t), in.Now, in.zone(t)))
		},
		"render_date": func(t *testing.T, in input) (any, error) {
			if s := values.RenderDate(in.text(t)); s != "" {
				return s, nil
			}
			return nil, nil
		},
		"days_since": func(t *testing.T, in input) (any, error) {
			return values.DaysSince(in.text(t), in.Now), nil
		},
		"priority": func(t *testing.T, in input) (any, error) {
			return values.ParsePriority(in.text(t), in.Severities)
		},
		"relation_kind": func(t *testing.T, in input) (any, error) {
			kind, inverse, err := values.RelationKind(in.text(t))
			return map[string]string{"kind": kind, "inverse": inverse}, err
		},
		"label_key": func(t *testing.T, in input) (any, error) {
			return values.FoldLabel(in.Title), nil
		},
	}
}

func TestTables(t *testing.T) {
	handlers := ops(t)
	for _, file := range []string{"dates.json", "priorities.json"} {
		raw, err := os.ReadFile("../../tests/cases/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var table struct {
			Groups []struct {
				Op    string     `json:"op"`
				Cases []testCase `json:"cases"`
			} `json:"groups"`
		}
		if err := json.Unmarshal(raw, &table); err != nil {
			t.Fatal(err)
		}
		for _, group := range table.Groups {
			run, ok := handlers[group.Op]
			if !ok {
				t.Fatalf("%s: no handler for %q", file, group.Op)
			}
			for _, c := range group.Cases {
				t.Run(group.Op+"/"+c.Name, func(t *testing.T) {
					got, err := run(t, c.In)
					if c.Error {
						if err == nil {
							t.Fatalf("got %v, want an error", got)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					assertJSON(t, got, c.Out)
				})
			}
		}
	}
}

func assertJSON(t *testing.T, got any, want json.RawMessage) {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if err := json.Unmarshal(gotJSON, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want, &b); err != nil {
		t.Fatal(err)
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if string(x) != string(y) {
		t.Errorf("got %s, want %s", x, y)
	}
}

func TestDurationTooLong(t *testing.T) {
	if _, err := values.ParseDuration("99999999999999999w"); err == nil {
		t.Fatal("want an error")
	}
}

func TestSummerTimeEdges(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		// The repeated hour is the first one; the skipped hour moves on.
		"2026-10-25 02:30": "2026-10-25T02:30:00+02:00",
		"2026-03-29 02:30": "2026-03-29T03:30:00+02:00",
	} {
		got, err := values.ParseDateTime(text, time.Time{}, zone)
		if err != nil || values.FormatDateTime(got) != want {
			t.Errorf("%s: got %v %v, want %s", text, got, err, want)
		}
	}
}

// The error names short forms, so each of them has to be read.
func TestTheErrorOfADateNamesWhatIsRead(t *testing.T) {
	_, err := values.ParseDateTime("someday", time.Time{}, time.UTC)
	want := `cannot read date "someday": use ISO-8601, e.g. 2026-08-01 or 2026-08-01T09:00:00+02:00, today, tomorrow or +3d`
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	for _, text := range []string{"today", "tomorrow", "+3d"} {
		if _, err := values.DueBeforeBound(text, time.Time{}, time.UTC); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
}

// A title in plain ASCII has a shorter way to its key. The accent sends the same text the long way.
func TestFoldLabelOfASCII(t *testing.T) {
	for char := range rune(utf8.RuneSelf) {
		title := "A" + string(char) + "Z" + string(char)
		if got, want := values.FoldLabel(title), values.FoldLabel("É"+title); "e"+got != want {
			t.Errorf("%q: got %q, want %q", title, got, want[1:])
		}
	}
}
