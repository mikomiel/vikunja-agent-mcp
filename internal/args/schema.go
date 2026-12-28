package args

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// Schema describes the arguments of a tool to a client. It comes from the struct that Decode
// fills, so the two cannot differ. A field with the tag `arg:"required"` has to be given; the value
// that any other field has in defaults is its default. The tag `arg:"hidden"` is for another name of an
// argument, which is accepted and not described.
func Schema(defaults any) (jsontext.Value, error) {
	var properties, required []string
	for _, one := range arguments(reflect.ValueOf(defaults)) {
		if one.hidden {
			continue
		}
		kind, known := types[one.value.Type()]
		if !known {
			return nil, fmt.Errorf("argument %s has the type %s, which has no schema", one.name, one.value.Type())
		}
		switch {
		case one.required:
			required = append(required, strconv.Quote(one.name))
		case one.value.Kind() != reflect.Pointer:
			fallback, err := json.Marshal(one.value.Interface())
			if err != nil {
				return nil, fmt.Errorf("the default of %s: %w", one.name, err)
			}
			kind += `,"default":` + string(fallback)
		}
		properties = append(properties, strconv.Quote(one.name)+":{"+kind+"}")
	}
	schema := `{"type":"object","properties":{` + strings.Join(properties, ",") + `}`
	if len(required) > 0 {
		schema += `,"required":[` + strings.Join(required, ",") + `]`
	}
	return jsontext.Value(schema + "}"), nil
}

var types = map[reflect.Type]string{
	reflect.TypeFor[string]():     `"type":"string"`,
	reflect.TypeFor[*string]():    `"type":["string","null"]`,
	reflect.TypeFor[Int]():        `"type":"integer"`,
	reflect.TypeFor[*Int]():       `"type":["integer","null"]`,
	reflect.TypeFor[Bool]():       `"type":"boolean"`,
	reflect.TypeFor[Ref]():        `"type":["integer","string"]`,
	reflect.TypeFor[*Ref]():       `"type":["integer","string","null"]`,
	reflect.TypeFor[Names]():      `"type":"array","items":{"type":"string"}`,
	reflect.TypeFor[*Names]():     `"type":["array","string","null"],"items":{"type":"string"}`,
	reflect.TypeFor[*Titles]():    `"type":["array","string","null"],"items":{"type":"string"}`,
	reflect.TypeFor[*Sentences](): `"type":["array","string","null"],"items":{"type":"string"}`,
	reflect.TypeFor[*Choices]():   `"type":["array","string","null"],"items":{"type":"string"}`,
	reflect.TypeFor[Tasks]():      `"type":["array","integer","string"],"items":{"type":["integer","string"]}`,
	reflect.TypeFor[*Refs]():      `"type":["array","integer","string","null"],"items":{"type":["integer","string"]}`,
}

type argument struct {
	name     string
	required bool
	hidden   bool
	value    reflect.Value
}

// arguments lists the fields of a struct, those of embedded structs among them.
func arguments(of reflect.Value) []argument {
	var all []argument
	for i := range of.NumField() {
		field := of.Type().Field(i)
		if field.Anonymous || field.Tag.Get("json") == ",embed" {
			all = append(all, arguments(of.Field(i))...)
			continue
		}
		all = append(all, argument{field.Tag.Get("json"), field.Tag.Get("arg") == "required", field.Tag.Get("arg") == "hidden", of.Field(i)})
	}
	return all
}
