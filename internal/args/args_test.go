package args_test

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/mikomiel/vikunja-agent-mcp/internal/args"
)

func TestListArguments(t *testing.T) {
	content, err := os.ReadFile("../../tests/cases/lists.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Groups []struct {
			Cases []struct {
				Name string
				In   struct {
					Value jsontext.Value
					Kind  string
				}
				Out   []any
				Error bool
			}
		}
	}
	if err := json.Unmarshal(content, &table, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatal(err)
	}
	for _, one := range table.Groups[0].Cases {
		t.Run(one.Name, func(t *testing.T) {
			var in struct {
				Names     *args.Names     `json:"names"`
				Sentences *args.Sentences `json:"sentences"`
				Refs      *args.Refs      `json:"refs"`
			}
			err := args.Decode([]byte(`{"`+one.In.Kind+`":`+string(one.In.Value)+`}`), &in)
			if one.Error {
				if err == nil {
					t.Fatalf("accepted %s as %+v", one.In.Value, in)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []any
			switch {
			case in.Names != nil:
				got = values(*in.Names)
			case in.Sentences != nil:
				got = values(*in.Sentences)
			case in.Refs != nil:
				got = []any{}
				for _, ref := range *in.Refs {
					if id, stated := ref.ID(); stated {
						got = append(got, float64(id))
					} else {
						got = append(got, string(ref))
					}
				}
			}
			if !reflect.DeepEqual(got, one.Out) {
				t.Errorf("got %#v, want %#v", got, one.Out)
			}
		})
	}
}

func values(list []string) []any {
	out := []any{}
	for _, one := range list {
		out = append(out, one)
	}
	return out
}

// One task is read as it was before several could be named, and its errors are the same.
func TestTasks(t *testing.T) {
	for in, want := range map[string]string{
		`"DEMO-1"`: "DEMO-1", `7`: "7", `"#21"`: "#21", `"MY APP-1"`: "MY APP-1", `""`: "", `["DEMO-1"]`: "DEMO-1",
		`["DEMO-1", 7]`: "DEMO-1|7", `"DEMO-1, 7"`: "DEMO-1|7", `"DEMO-1\nDEMO-2"`: "DEMO-1|DEMO-2", `"[7, 8]"`: "7|8",
		`[]`: "!must be an id or a name, not []", `7.5`: "!must be an id or a name, not 7.5", `true`: "!must be an id or a name, not true",
		`{"id": 7}`: `!must be an id or a name, not {"id": 7}`, `[true]`: "!every entry must be a text",
	} {
		var got args.Tasks
		err := json.Unmarshal([]byte(in), &got)
		if wrong, fails := strings.CutPrefix(want, "!"); fails {
			if err == nil || !strings.Contains(err.Error(), wrong) {
				t.Errorf("%s: got %q and %v, want an error with %q", in, got, err, wrong)
			}
			continue
		}
		var words []string
		for _, one := range got {
			words = append(words, string(one))
		}
		if text := strings.Join(words, "|"); err != nil || len(got) == 0 || text != want {
			t.Errorf("%s: got %q and %v, want %q", in, text, err, want)
		}
	}
}

type example struct {
	TaskID args.Ref  `json:"task_id"`
	Limit  args.Int  `json:"limit"`
	Done   args.Bool `json:"done"`
	Mode   string    `json:"mode"`
	Note   *string   `json:"note"`
	Remark *string   `json:"remark" arg:"hidden"`
}

func TestDecode(t *testing.T) {
	for _, one := range []struct {
		name, in string
		want     example
		err      string
	}{
		{name: "nothing keeps the defaults", in: `{}`, want: example{Limit: 50, Mode: "add"}},
		{name: "a number as an id", in: `{"task_id": 12}`, want: example{TaskID: "12", Limit: 50, Mode: "add"}},
		{name: "numbers in other forms", in: `{"limit": "5", "done": "True"}`, want: example{Limit: 5, Done: true, Mode: "add"}},
		{name: "a whole fraction", in: `{"limit": 5.0}`, want: example{Limit: 5, Mode: "add"}},
		{name: "null keeps the defaults", in: ` null `, want: example{Limit: 50, Mode: "add"}},
		{name: "null for a number", in: `{"limit": null}`, err: "argument limit: must not be null"},
		{name: "null for a text", in: `{"mode": null}`, err: "argument mode: must not be null"},
		{name: "null for what may be null", in: `{"note": null}`, want: example{Limit: 50, Mode: "add"}},
		{name: "a name that is not described", in: `{"remark": null}`, want: example{Limit: 50, Mode: "add"}},
		{name: "a fraction", in: `{"limit": 5.5}`, err: "limit"},
		{name: "an unknown argument", in: `{"lable": "bug"}`, err: `unknown argument "lable" (this tool has: task_id, limit, done, mode, note)`},
		{name: "another case of the name", in: `{"Limit": 5}`, err: `unknown argument "Limit"`},
		{name: "a number for a text", in: `{"note": 5}`, err: "argument note: must be a string, not a number"},
		{name: "no object", in: `[]`, err: "JSON object"},
	} {
		t.Run(one.name, func(t *testing.T) {
			got := example{Limit: 50, Mode: "add"}
			err := args.Decode([]byte(one.in), &got)
			if one.err != "" {
				if err == nil || !strings.Contains(err.Error(), one.err) {
					t.Fatalf("got the error %v, want one with %q", err, one.err)
				}
				return
			}
			if err != nil || got != one.want {
				t.Errorf("got %+v and %v, want %+v", got, err, one.want)
			}
		})
	}
}

// Nothing is not an empty list: a tool that replaces a list with nothing removes all of it.
func TestWhatIsANumber(t *testing.T) {
	for ref, want := range map[args.Ref]bool{
		"42": true, "0": true, "-1": true, "+7": true, "9223372036854775808": true,
		"": false, "-": false, "-+5": false, "4.0": false, "DEMO-12": false, "99999999999999999999 plan": false,
	} {
		if got := ref.IsNumber(); got != want {
			t.Errorf("%q: %v", ref, got)
		}
	}
}

func TestBool(t *testing.T) {
	for in, want := range map[string]bool{
		"1": true, `"1"`: true, `"yes"`: true, `"On"`: true, "0": false, `"0"`: false, `"no"`: false, `"OFF"`: false,
	} {
		got := args.Bool(!want)
		if err := json.Unmarshal([]byte(in), &got); err != nil || bool(got) != want {
			t.Errorf("%s: got %v and %v", in, got, err)
		}
	}
	for _, in := range []string{"2", "-1", `"maybe"`, `""`, "[]"} {
		var got args.Bool
		if err := json.Unmarshal([]byte(in), &got); err == nil {
			t.Errorf("%s was accepted as %v", in, got)
		}
	}
}

func TestAnUnlistedArgument(t *testing.T) {
	got := example{}
	if err := args.Decode([]byte(`{"mode": "set"}`), &got, "mode"); err != nil || got.Mode != "set" {
		t.Errorf("it is still accepted: got %+v and %v", got, err)
	}
	err := args.Decode([]byte(`{"name": "x"}`), &got, "mode")
	if want := `unknown argument "name" (this tool has: task_id, limit, done, note)`; err == nil || err.Error() != want {
		t.Errorf("got the error %v, want %q", err, want)
	}
}

func TestRequiredArguments(t *testing.T) {
	for _, in := range []string{"", "null", "{}", `{"mode": "set"}`, `{"names": null}`} {
		var out struct {
			Mode  string     `json:"mode"`
			Names args.Names `json:"names" arg:"required"`
		}
		if err := args.Decode([]byte(in), &out); err == nil || err.Error() != "argument names is required" {
			t.Errorf("%q: got the error %v", in, err)
		}
	}
	var pointer struct {
		Names *args.Names `json:"names" arg:"required"`
	}
	if err := args.Decode([]byte(`{"names": null}`), &pointer); err == nil || err.Error() != "argument names is required" {
		t.Errorf("null for a pointer: got the error %v", err)
	}
	var out struct {
		Names args.Names `json:"names" arg:"required"`
	}
	if err := args.Decode([]byte(`{"names": []}`), &out); err != nil {
		t.Errorf("an empty list: %v", err)
	}
}

func TestSchema(t *testing.T) {
	got, err := args.Schema(struct {
		Name args.Ref `json:"name" arg:"required"`
		example
	}{Limit: 50, Mode: "add"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"object","properties":{"name":{"type":["integer","string"]},"task_id":{"type":["integer","string"],"default":""},` +
		`"limit":{"type":"integer","default":50},"done":{"type":"boolean","default":false},` +
		`"mode":{"type":"string","default":"add"},` +
		`"note":{"type":["string","null"]}},"required":["name"]}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if _, err := args.Schema(struct{ X float64 }{}); err == nil {
		t.Error("a type without a schema was accepted")
	}
}
