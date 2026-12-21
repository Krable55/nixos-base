package views

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// testdata/library_contract holds verbatim copies of the TV repository's contract/ files.

func libContractFile(t testing.TB, name string) map[string]any {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "library_contract", name))
	if err != nil {
		t.Fatal(err)
	}
	v, err := Decode(body)
	if err != nil {
		t.Fatal(err)
	}
	return v.(map[string]any)
}

// libSchema checks values against the draft-07 keywords library.v2 uses; any other keyword panics, so
// a rule can never be skipped in silence.
type libSchema struct {
	files    map[string]map[string]any
	patterns map[string]*regexp.Regexp
}

func libNewSchema(t testing.TB) *libSchema {
	s := &libSchema{files: map[string]map[string]any{}, patterns: map[string]*regexp.Regexp{}}
	for _, name := range []string{"library.v2.schema.json", "play.v2.schema.json", "pairing.v2.schema.json"} {
		s.files[name] = libContractFile(t, name)
	}
	return s
}

func (s *libSchema) definition(v any, name string) error {
	return s.ref(v, "library.v2.schema.json", "#/definitions/"+name)
}

func (s *libSchema) ref(v any, file, ref string) error {
	target, name, ok := strings.Cut(ref, "#/definitions/")
	if target == "" {
		target = file
	}
	defs, _ := s.files[target]["definitions"].(map[string]any)
	schema, found := defs[name].(map[string]any)
	if !ok || !found {
		panic("unresolved $ref " + ref)
	}
	return s.check(v, target, schema)
}

func (s *libSchema) check(v any, file string, schema map[string]any) error {
	num := func(key string) float64 {
		f, err := schema[key].(json.Number).Float64()
		if err != nil {
			panic(err)
		}
		return f
	}
	for key, rule := range schema {
		bad := false
		switch key {
		case "$comment", "description", "title":
		case "$ref":
			if err := s.ref(v, file, rule.(string)); err != nil {
				return err
			}
		case "allOf":
			for _, sub := range rule.([]any) {
				if err := s.check(v, file, sub.(map[string]any)); err != nil {
					return err
				}
			}
		case "anyOf":
			bad = true
			for _, sub := range rule.([]any) {
				bad = bad && s.check(v, file, sub.(map[string]any)) != nil
			}
		case "const":
			bad = !reflect.DeepEqual(v, rule)
		case "enum":
			bad = true
			for _, one := range rule.([]any) {
				bad = bad && !reflect.DeepEqual(v, one)
			}
		case "type":
			switch rule {
			case "object":
				_, ok := v.(map[string]any)
				bad = !ok
			case "array":
				_, ok := v.([]any)
				bad = !ok
			case "string":
				_, ok := v.(string)
				bad = !ok
			case "boolean":
				_, ok := v.(bool)
				bad = !ok
			case "integer":
				_, ok := asInt(v)
				bad = !ok
			default:
				panic(fmt.Sprint("unknown type ", rule))
			}
		case "pattern":
			if s.patterns[rule.(string)] == nil {
				s.patterns[rule.(string)] = regexp.MustCompile(rule.(string))
			}
			str, ok := v.(string)
			bad = ok && !s.patterns[rule.(string)].MatchString(str)
		case "minLength", "maxLength":
			str, ok := v.(string)
			n := float64(utf8.RuneCountInString(str))
			bad = ok && (key == "minLength" && n < num(key) || key == "maxLength" && n > num(key))
		case "minimum", "maximum":
			n, ok := downloadFloat(v)
			bad = ok && (key == "minimum" && n < num(key) || key == "maximum" && n > num(key))
		case "minItems", "maxItems":
			list, ok := v.([]any)
			n := float64(len(list))
			bad = ok && (key == "minItems" && n < num(key) || key == "maxItems" && n > num(key))
		case "items":
			list, _ := v.([]any)
			for _, one := range list {
				if err := s.check(one, file, rule.(map[string]any)); err != nil {
					return err
				}
			}
		case "required":
			if obj, ok := v.(map[string]any); ok {
				for _, name := range rule.([]any) {
					if _, held := obj[name.(string)]; !held {
						return fmt.Errorf("%v is missing", name)
					}
				}
			}
		case "properties":
			obj, _ := v.(map[string]any)
			for name, sub := range rule.(map[string]any) {
				if one, held := obj[name]; held {
					if err := s.check(one, file, sub.(map[string]any)); err != nil {
						return fmt.Errorf("%s: %w", name, err)
					}
				}
			}
		case "additionalProperties":
			if rule != false {
				panic("additionalProperties is not false")
			}
			props, _ := schema["properties"].(map[string]any)
			obj, _ := v.(map[string]any)
			for name := range obj {
				if _, known := props[name]; !known {
					return fmt.Errorf("%s is not allowed", name)
				}
			}
		default:
			panic("unknown schema keyword " + key)
		}
		if bad {
			return fmt.Errorf("%v breaks %s %v", v, key, rule)
		}
	}
	return nil
}

// libProcedural is library.v2's "Procedural rules" over either answer.
func libProcedural(v any) error {
	movie := func(m map[string]any) error {
		resume, _ := asInt(m["resume_ticks"])
		if runtime, ok := asInt(m["runtime_ticks"]); ok && resume != 0 && resume >= runtime {
			return fmt.Errorf("resume %d at or past runtime %d", resume, runtime)
		}
		for field, size := range map[string]string{"poster": "w342", "backdrop": "w1280"} {
			if art, ok := m[field].(string); ok && !strings.HasPrefix(art, "/img/l/"+size+"/"+str(m["id"])+"/") {
				return fmt.Errorf("%s is %s", field, art)
			}
		}
		return nil
	}
	obj := v.(map[string]any)
	if item, ok := obj["item"].(map[string]any); ok {
		return movie(item)
	}
	last, all := -1, map[string]bool{}
	for _, row := range objects(obj["rows"]) {
		at := map[string]int{"continue": 0, "recent": 1}[str(row["id"])]
		if at <= last {
			return fmt.Errorf("row %v repeats or is out of order", row["id"])
		}
		last = at
		seen := map[string]bool{}
		for _, m := range objects(row["items"]) {
			id := str(m["id"])
			if seen[id] {
				return fmt.Errorf("%s repeats", id)
			}
			seen[id], all[id] = true, true
			if err := movie(m); err != nil {
				return err
			}
		}
	}
	if total, _ := asInt(obj["total"]); total < int64(len(all)) {
		return fmt.Errorf("total %d below %d listed", total, len(all))
	}
	return nil
}

// libCheck fails unless body is a valid answer of the named definition: its art paths are checked by
// the schema's pattern and libProcedural's id and size rule.
func libCheck(t testing.TB, s *libSchema, body []byte, definition string) {
	t.Helper()
	v, err := Decode(body)
	if err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	if err := s.definition(v, definition); err != nil {
		t.Fatalf("schema: %v: %s", err, body)
	}
	if err := libProcedural(v); err != nil {
		t.Fatalf("procedural: %v: %s", err, body)
	}
	if strings.Contains(string(body), libUserID) {
		t.Fatalf("body holds the user id: %s", body)
	}
}

// The checker itself: it accepts every example, and refuses every $invalid and $procedural one.
func TestLibraryContractChecker(t *testing.T) {
	s, examples := libNewSchema(t), libContractFile(t, "library.v2.json")
	count := 0
	for _, def := range []string{"libraryResponse", "libraryItemResponse"} {
		for i, v := range examples[def].([]any) {
			count++
			if err := s.definition(v, def); err != nil {
				t.Errorf("%s %d: %v", def, i, err)
			}
			if err := libProcedural(v); err != nil {
				t.Errorf("%s %d: %v", def, i, err)
			}
		}
		for i, v := range examples["$invalid"].(map[string]any)[def].([]any) {
			count++
			if s.definition(v, def) == nil {
				t.Errorf("$invalid %s %d passes the schema", def, i)
			}
		}
		for i, v := range examples["$procedural"].(map[string]any)[def].([]any) {
			count++
			if err := s.definition(v, def); err != nil {
				t.Errorf("$procedural %s %d breaks the schema: %v", def, i, err)
			}
			if libProcedural(v) == nil {
				t.Errorf("$procedural %s %d passes", def, i)
			}
		}
	}
	if count < 40 {
		t.Errorf("only %d samples", count)
	}
}
