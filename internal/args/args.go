// Package args reads the arguments of a tool call.
//
// Clients do not all send what the schema asks for: a list comes as one string, as JSON inside a
// string or with each entry in a box, and a number comes as a string. Each of these has one clear
// meaning and is accepted. An argument that the tool does not have is refused, because dropping it
// would do something else than the caller asked for.
package args

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Decode reads arguments into in, a pointer to a struct that holds the defaults. No arguments and
// null keep them all. A null for an optional argument is refused, unless its field is a pointer: the
// decoder would set the field to zero, and the call would run without its default. A required
// argument that is not there, or is null, is refused too: nothing is not the same as an empty list.
// An argument in unlisted is accepted, and the error for an unknown one does not name it.
func Decode(raw []byte, in any, unlisted ...string) error {
	if raw = bytes.TrimSpace(raw); len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	fields := arguments(reflect.ValueOf(in).Elem())
	var given map[string]jsontext.Value
	if json.Unmarshal(raw, &given) == nil {
		for _, one := range fields {
			if given[one.name].Kind() == 'n' && (one.required || one.value.Kind() != reflect.Pointer) {
				if one.required {
					return fmt.Errorf("argument %s is required", one.name)
				}
				return fmt.Errorf("argument %s: must not be null; leave it out for its default", one.name)
			}
		}
	}
	err := json.Unmarshal(raw, in, json.RejectUnknownMembers(true))
	if err == nil {
		for _, one := range fields {
			if one.required && given[one.name] == nil {
				return fmt.Errorf("argument %s is required", one.name)
			}
		}
	}
	var wrong *json.SemanticError
	if !errors.As(err, &wrong) {
		return err
	}
	name := strings.SplitN(string(wrong.JSONPointer), "/", 3)
	if len(name) < 2 {
		return errors.New("the arguments must be a JSON object")
	}
	switch {
	case errors.Is(err, json.ErrUnknownName):
		var known []string
		for _, one := range fields {
			if !one.hidden && !slices.Contains(unlisted, one.name) {
				known = append(known, one.name)
			}
		}
		return fmt.Errorf("unknown argument %q (this tool has: %s)", name[1], strings.Join(known, ", "))
	case wrong.Err != nil:
		return fmt.Errorf("argument %s: %w", name[1], wrong.Err)
	}
	return fmt.Errorf("argument %s: must be a string, not a %s", name[1], wrong.JSONKind)
}

// Given lists the arguments of in that raw holds, by name and in the order of the schema. Another name
// can be any text of the caller, so it is left out, and so are all values.
func Given(raw []byte, in any) []string {
	var given map[string]jsontext.Value
	if json.Unmarshal(raw, &given) != nil {
		return nil
	}
	var names []string
	for _, one := range arguments(reflect.ValueOf(in).Elem()) {
		if _, ok := given[one.name]; ok {
			names = append(names, one.name)
		}
	}
	return names
}

// Int is a whole number. "5" and 5.0 are 5.
type Int int

func (n *Int) UnmarshalJSON(raw []byte) error {
	number, err := strconv.ParseFloat(strings.TrimSpace(strings.Trim(string(raw), `"`)), 64)
	if err != nil || number != math.Trunc(number) || math.Abs(number) > 1<<31 {
		return fmt.Errorf("must be a whole number, not %s", raw)
	}
	*n = Int(number)
	return nil
}

// Bool is true or false. The words in a string count too, and so do 1, yes and on.
type Bool bool

func (b *Bool) UnmarshalJSON(raw []byte) error {
	switch strings.ToLower(strings.Trim(string(raw), `"`)) {
	case "true", "1", "yes", "on":
		*b = true
	case "false", "0", "no", "off":
		*b = false
	default:
		return fmt.Errorf("must be true or false, not %s", raw)
	}
	return nil
}

// Ref names a task, a project or a lane: its id in digits, an identifier or a name.
type Ref string

func (r *Ref) UnmarshalJSON(raw []byte) error {
	text, ok := scalar(raw, true)
	if !ok {
		return fmt.Errorf("must be an id or a name, not %s", raw)
	}
	*r = Ref(text)
	return nil
}

// IsNumber reports whether the reference is a whole number, and so no name. 0 and -1 are ids that
// nothing has, and neither is a number that is too large for an id.
func (r Ref) IsNumber() bool {
	digits := string(r)
	if digits != "" && (digits[0] == '+' || digits[0] == '-') {
		digits = digits[1:]
	}
	return digits != "" && strings.Trim(digits, "0123456789") == ""
}

// ID returns the id that the reference states, if it states one.
func (r Ref) ID() (int64, bool) {
	id, err := strconv.ParseInt(string(r), 10, 64)
	return id, err == nil && id > 0
}

// Names is a list of names. A string is split at commas and line breaks, never at spaces.
type Names []string

func (n *Names) UnmarshalJSON(raw []byte) error {
	list, err := readList(raw, ",\n\r", false)
	*n = list
	return err
}

// Titles is Names that also keeps the entries of a JSON list as the call sent them.
type Titles struct {
	Names Names
	// Exact is nil unless the call sent a JSON list. Only a list states each title on its own and
	// letter for letter: a string is split at commas and can itself hold a list or item tags.
	Exact []string
}

func (t *Titles) UnmarshalJSON(raw []byte) error {
	if err := t.Names.UnmarshalJSON(raw); err != nil || jsontext.Value(raw).Kind() != '[' {
		return err
	}
	list, err := unboxed(raw)
	if err != nil {
		return err
	}
	t.Exact = []string{}
	for _, one := range list {
		var title string
		if err := json.Unmarshal(one, &title); err != nil {
			return err
		}
		if title != "" {
			t.Exact = append(t.Exact, title)
		}
	}
	return nil
}

// Sentences is a list of texts. A string is split at line breaks only.
type Sentences []string

func (s *Sentences) UnmarshalJSON(raw []byte) error {
	list, err := readList(raw, "\n\r", false)
	*s = list
	return err
}

// Choices is Sentences that keeps blank entries of a JSON list, so that a blank entry cannot drop
// out and shift the position of the entries after it.
type Choices []string

func (c *Choices) UnmarshalJSON(raw []byte) error {
	inside := jsontext.Value(raw)
	if inside.Kind() == '"' {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			if parsed := jsontext.Value(strings.TrimSpace(text)); parsed.IsValid() && parsed.Kind() == '[' {
				inside = parsed
			}
		}
	}
	if inside.Kind() == '[' {
		list, err := unboxed(inside)
		if err != nil {
			return err
		}
		out := make([]string, 0, len(list))
		for _, one := range list {
			text, ok := scalar(one, false)
			if !ok {
				return fmt.Errorf("every entry must be a text, not %s", one)
			}
			out = append(out, text)
		}
		*c = out
		return nil
	}
	var sentences Sentences
	if err := sentences.UnmarshalJSON(raw); err != nil {
		return err
	}
	*c = Choices(sentences)
	return nil
}

// Refs is a list of tasks. A string is split at commas and white space.
type Refs []Ref

func (r *Refs) UnmarshalJSON(raw []byte) error {
	list, err := readList(raw, ", \t\n\r", true)
	*r = refs(list)
	return err
}

func refs(list []string) []Ref {
	out := make([]Ref, len(list))
	for i, one := range list {
		out[i] = Ref(one)
	}
	return out
}

// Tasks is one task or several, and never none: what is no list is read as a Ref. A string is split
// like Names, because the identifier of a project, and so of its tasks, can have a space.
type Tasks []Ref

func (t *Tasks) UnmarshalJSON(raw []byte) error {
	if kind := jsontext.Value(raw).Kind(); kind == '"' || kind == '[' {
		list, err := readList(raw, ",\n\r", true)
		if err != nil || len(list) > 0 {
			*t = refs(list)
			return err
		}
	}
	var one Ref
	err := one.UnmarshalJSON(raw)
	*t = Tasks{one}
	return err
}

var (
	itemTag = regexp.MustCompile(`(?s)<item>(.*?)</item>`)
	// What can stand around the items of a list: white space, commas and the tags of a wrapper,
	// which can have attributes.
	aroundItems = regexp.MustCompile(`[\s\p{Z},、，]+|</?[\pL_][^<>]*>`)
)

// readList reads a list in any of the forms that clients send.
func readList(raw jsontext.Value, separators string, numbers bool) ([]string, error) {
	if raw.Kind() == '[' {
		return entries(raw, numbers)
	}
	if raw.Kind() == '{' {
		return entries([]byte("["+string(raw)+"]"), numbers)
	}
	text, ok := scalar(raw, true)
	if !ok {
		return nil, fmt.Errorf("must be a list, not %s", raw)
	}
	text = strings.TrimSpace(text)
	if inside := jsontext.Value(text); inside.IsValid() {
		switch inside.Kind() {
		case '[':
			return entries(inside, true)
		case '"':
			return entries([]byte("["+text+"]"), numbers)
		}
	}
	var parts []string
	tagged := itemTag.FindAllStringSubmatch(text, -1)
	// A text that says more than its items is no list of them: it only mentions the tag.
	if tagged != nil && aroundItems.ReplaceAllString(itemTag.ReplaceAllString(text, ""), "") == "" {
		for _, one := range tagged {
			parts = append(parts, one[1])
		}
	} else {
		parts = strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(separators, r) })
	}
	return tidy(parts), nil
}

// unboxed reads a JSON list. A client may put each of its values in a box: {"item": "bug"}.
func unboxed(raw []byte) ([]jsontext.Value, error) {
	var list []jsontext.Value
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	for i, one := range list {
		var box map[string]jsontext.Value
		if one.Kind() == '{' && json.Unmarshal(one, &box) == nil && len(box) == 1 {
			for _, inside := range box {
				list[i] = inside
			}
		}
	}
	return list, nil
}

// entries reads a JSON list of texts.
func entries(raw []byte, numbers bool) ([]string, error) {
	list, err := unboxed(raw)
	if err != nil {
		return nil, err
	}
	var parts []string
	for _, one := range list {
		text, ok := scalar(one, numbers)
		if !ok {
			return nil, fmt.Errorf("every entry must be a text, not %s", one)
		}
		parts = append(parts, text)
	}
	return tidy(parts), nil
}

func tidy(parts []string) []string {
	list := []string{}
	for _, one := range parts {
		if one = strings.TrimSpace(one); one != "" {
			list = append(list, one)
		}
	}
	return list
}

// scalar returns the text of a JSON string or, with numbers, of a whole number.
func scalar(raw jsontext.Value, numbers bool) (string, bool) {
	switch raw.Kind() {
	case '"':
		var text string
		err := json.Unmarshal(raw, &text)
		return strings.TrimSpace(text), err == nil
	case '0':
		_, err := strconv.ParseInt(string(raw), 10, 64)
		return string(raw), numbers && err == nil
	}
	return "", false
}
