// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/service"
	"github.com/mughr4m/harbour/internal/trigger"
)

// outputSchema reads the published schema. The strict form also refuses fields
// that the schema does not describe, which the published one allows.
func outputSchema(t *testing.T, definition string, strict bool) *jsonschema.Resolved {
	t.Helper()
	data, err := os.ReadFile("../../docs/output.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	if definition != "" {
		delete(root, "anyOf")
		root["allOf"] = []any{map[string]any{"$ref": "#/definitions/" + definition}}
	}
	var close func(any)
	close = func(node any) {
		switch node := node.(type) {
		case map[string]any:
			for _, below := range node {
				close(below)
			}
			if _, ok := node["properties"].(map[string]any); ok && node["type"] == "object" {
				node["additionalProperties"] = false
			}
		case []any:
			for _, below := range node {
				close(below)
			}
		}
	}
	if strict {
		close(root)
	}
	if data, err = json.Marshal(root); err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// matches compares every line of an output with the schema.
func matches(t *testing.T, name, definition string, out []byte) {
	t.Helper()
	whole, strict := outputSchema(t, "", false), outputSchema(t, definition, true)
	lines := 0
	for line := range bytes.Lines(out) {
		lines++
		var value any
		if err := json.Unmarshal(line, &value); err != nil {
			t.Errorf("%s: %v in %s", name, err, line)
			continue
		}
		if err := whole.Validate(value); err != nil {
			t.Errorf("%s: %v\n%s", name, err, line)
		}
		if err := strict.Validate(value); err != nil {
			t.Errorf("%s as %s: %v\n%s", name, definition, err, line)
		}
	}
	if lines == 0 {
		t.Errorf("%s printed nothing", name)
	}
}

// The texts that have only a few possible values.
var chosenTexts = map[string]string{
	"id": "20260101-000000-abcdef-01", "by": run.ByCommand, "outcome": "failed", "event": trigger.Started, "missed": trigger.Once,
	"state": "waiting", "waiting_for": run.ForTurn, "type": "text", "checksum": "sha256:0", "sha256": strings.Repeat("0", 64), "source": "end", "purpose": run.ForStep,
}

// filled is a value in which every field has a content, so its JSON has every key.
func filled(kind reflect.Type, key string, depth int) reflect.Value {
	value := reflect.New(kind).Elem()
	switch {
	case kind == reflect.TypeFor[time.Time]():
		value.Set(reflect.ValueOf(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
		return value
	case kind == reflect.TypeFor[run.Status]():
		value.SetString(string(run.Failed))
		return value
	}
	switch kind.Kind() {
	case reflect.Pointer:
		if depth < 12 {
			value.Set(reflect.New(kind.Elem()))
			value.Elem().Set(filled(kind.Elem(), key, depth+1))
		}
	case reflect.Struct:
		for i := range kind.NumField() {
			field := kind.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if field.IsExported() || field.Anonymous {
				value.Field(i).Set(filled(field.Type, name, depth+1))
			}
		}
		if kind == reflect.TypeFor[recipe.Recipe]() {
			value.FieldByName("Version").SetInt(1)
		}
		if kind == reflect.TypeFor[checkResult]() {
			value.FieldByName("Version").SetInt(1)
		}
	case reflect.Slice:
		if depth < 12 {
			value.Set(reflect.Append(value, filled(kind.Elem(), key, depth+1)))
		}
	case reflect.Map:
		value.Set(reflect.MakeMap(kind))
		value.SetMapIndex(reflect.ValueOf("A"), filled(kind.Elem(), "", depth+1))
	case reflect.String:
		text := chosenTexts[key]
		if text == "" {
			text = "text"
		}
		value.SetString(text)
	case reflect.Int, reflect.Int64:
		value.SetInt(2)
	case reflect.Bool:
		value.SetBool(true)
	default:
		panic(fmt.Sprintf("no value for %s", kind))
	}
	return value
}

func full[T any]() T { return filled(reflect.TypeFor[T](), "", 0).Interface().(T) }

// TestSchemaHasEveryField compares the schema with the types of the program in
// both directions: every field has a description, and none is made up.
func TestSchemaHasEveryField(t *testing.T) {
	kept := map[string]any{"run": "a", "version_name": "b", "files": full[[]run.File]()}
	for definition, value := range map[string]any{
		"log_line":      map[string]any{"version": 1, "type": "log", "log": full[run.Event]()},
		"result_line":   map[string]any{"version": 1, "type": "result", "result": full[run.Result]()},
		"files":         map[string]any{"version": 1, "run": "a", "files": full[[]run.File](), "versions": []any{kept}},
		"check":         full[checkResult](),
		"parts":         map[string]any{"version": 1, "parts": full[[]recipe.Part]()},
		"status":        map[string]any{"version": 1, "service": full[service.Status](), "runs": full[[]activeRun]()},
		"triggers":      map[string]any{"version": 1, "paused": true, "service": true, "triggers": full[[]seen]()},
		"trigger_times": map[string]any{"version": 1, "triggers": full[[]upcoming]()},
		"trigger_log":   map[string]any{"version": 1, "entries": full[[]trigger.Entry]()},
		"connections":   map[string]any{"version": 1, "engine": full[run.Connection](), "projects": full[[]projectSites]()},
		"reached":       map[string]any{"version": 1, "reached": full[[]reached]()},
	} {
		text, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		matches(t, "a full "+definition, definition, text)
		var parsed any
		if err := json.Unmarshal(text, &parsed); err != nil {
			t.Fatal(err)
		}
		undescribed(t, definition, definition, parsed, 0)
	}
}

var definitions = func() map[string]any {
	data, _ := os.ReadFile("../../docs/output.schema.json")
	var root struct{ Definitions map[string]any }
	_ = json.Unmarshal(data, &root)
	return root.Definitions
}()

// undescribed walks through a full value and the schema side by side, and
// reports fields of the schema that no output has.
func undescribed(t *testing.T, place, definition string, value any, depth int) {
	t.Helper()
	var walk func(place string, schema map[string]any, value any, depth int)
	walk = func(place string, schema map[string]any, value any, depth int) {
		if depth > 5 { // A result contains results.
			return
		}
		if all, ok := schema["allOf"].([]any); ok {
			schema = all[0].(map[string]any)
		}
		if name, ok := schema["$ref"].(string); ok {
			schema = definitions[strings.TrimPrefix(name, "#/definitions/")].(map[string]any)
		}
		if items, ok := schema["items"].(map[string]any); ok {
			if list, _ := value.([]any); len(list) > 0 {
				walk(place+"[]", items, list[0], depth+1)
			}
			return
		}
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			return
		}
		object, _ := value.(map[string]any)
		if got, want := slices.Sorted(maps.Keys(properties)), slices.Sorted(maps.Keys(object)); !slices.Equal(got, want) {
			t.Errorf("%s: the schema has %v, the output has %v", place, got, want)
		}
		for _, name := range schema["required"].([]any) {
			if _, ok := object[name.(string)]; !ok {
				t.Errorf("%s: %v is required and does not exist", place, name)
			}
		}
		for name, below := range properties {
			walk(place+"."+name, below.(map[string]any), object[name], depth+1)
		}
	}
	walk(place, definitions[definition].(map[string]any), value, depth)
}

// The values that the program can have are the values that the schema allows.
func TestSchemaStates(t *testing.T) {
	texts := func(definition, field string) []string {
		node := definitions[definition].(map[string]any)
		if field != "" {
			node = node["properties"].(map[string]any)[field].(map[string]any)
		}
		var all []string
		for _, value := range node["enum"].([]any) {
			all = append(all, value.(string))
		}
		return slices.Sorted(slices.Values(all))
	}
	var ends []string
	for status := range exitCodes {
		ends = append(ends, string(status))
	}
	for _, test := range []struct {
		definition, field string
		want              []string
	}{
		{"state", "", ends},
		{"event", "source", []string{string(run.Stdout), string(run.Stderr), string(run.Harbour), string(run.Begin), string(run.End)}},
		{"cancellation", "by", []string{run.ByCommand, run.ByPanel, run.ByKeyboard, run.ByTerminal}},
		{"trigger_entry", "event", []string{trigger.Started, trigger.Skipped, trigger.Ended}},
	} {
		if got := texts(test.definition, test.field); !slices.Equal(got, slices.Sorted(slices.Values(test.want))) {
			t.Errorf("%s %s: the schema has %v, the program has %v", test.definition, test.field, got, test.want)
		}
	}
}

// TestSchemaOfCommands runs every command that has --json.
func TestSchemaOfCommands(t *testing.T) {
	id := saveSet(t)
	good := write(t, "version: 1\nname: A\ntools: {python: [\"3.12\", \"3.13\"]}\nparts: {checks: checks.yml}\nenv: {B: [c, d]}\nschedule: every 6h\nsteps:\n- {name: First, use: checks, with: {X: a}}\n- {run: ls, needs: [First], network: [\"pypi.org\", \"a.org:80\"], keep: [a], reports: [r.xml], time: 5m}\n")
	if err := os.WriteFile(filepath.Join(good, "checks.yml"), []byte("version: 1\ninputs: {X: {options: [a, b], about: A text}, Y: {default: c}}\nsteps: [{run: ls}]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mistake := write(t, "version: 1\nsteps: []\n")
	if runtime.GOOS == "darwin" {
		var out, errors bytes.Buffer
		if code := command([]string{"trigger", "add", good}, &out, &errors); code != exitPassed {
			t.Fatalf("%s%s", &out, &errors)
		}
	}
	for _, test := range []struct {
		definition string
		args       []string
		macOnly    bool
	}{
		{"result_line", []string{"show", "--json"}, false},
		{"result_line", []string{"show", "--json", id + "-02"}, false},
		{"result_line", []string{"wait", "--json", id}, false},
		{"result_line", []string{"run", "--json", mistake}, true},
		{"result_line", []string{"run", "--json", t.TempDir()}, true},
		{"result_line", []string{"run", "--json", "--commit", "main", good}, true},
		{"result_line", []string{"run", "--json", "--commit", "main", "--staged", good}, true},
		{"files", []string{"files", "--json"}, false},
		{"files", []string{"files", "--json", id + "-01"}, false},
		{"check", []string{"check", "--json", good}, false},
		{"check", []string{"check", "--json", "--plan", good}, false},
		{"check", []string{"check", "--json", mistake}, false},
		{"check", []string{"check", "--json", t.TempDir()}, false},
		{"parts", []string{"parts", "--json", good}, false},
		{"status", []string{"status", "--json"}, true},
		{"triggers", []string{"trigger", "--json"}, true},
		{"trigger_times", []string{"trigger", "test", "--json"}, true},
		{"trigger_log", []string{"trigger", "log", "--json"}, true},
		{"connections", []string{"connections", "--json", good}, false},
		{"reached", []string{"connections", "--runs", "--json"}, false},
	} {
		if test.macOnly && runtime.GOOS != "darwin" {
			continue
		}
		var out, errors bytes.Buffer
		command(test.args, &out, &errors)
		matches(t, strings.Join(test.args, " "), test.definition, out.Bytes())
		if errors.Len() > 0 {
			t.Errorf("%v: %s", test.args, &errors)
		}
	}
	// The saved log of the test has no numbers and times, so a whole one is used.
	event, err := json.Marshal(full[run.Event]())
	if err != nil {
		t.Fatal(err)
	}
	data := os.Getenv("HARBOUR_DATA")
	if err := os.WriteFile(filepath.Join(data, "runs", id+"-01", "log.jsonl"), append(event, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errors bytes.Buffer
	command([]string{"show", "--json", "--log", id + "-01"}, &out, &errors)
	log, result, _ := bytes.Cut(out.Bytes(), []byte("\n"))
	matches(t, "the log", "log_line", log)
	matches(t, "the result after the log", "result_line", result)
}

// TestVMOutputMatchesTheSchema compares what a real run prints.
func TestVMOutputMatchesTheSchema(t *testing.T) {
	if os.Getenv("HARBOUR_VM_TESTS") == "" {
		t.Skip("set HARBOUR_VM_TESTS=1 to start real virtual machines")
	}
	data, err := os.MkdirTemp("", "hb") // Short enough for the path of a socket.
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(data)
	t.Setenv("HARBOUR_DATA", data)
	project := write(t, `version: 1
image: [docker.io/library/alpine:3.21, docker.io/library/alpine:3.22]
limits: {memory: 512MB}
steps:
  - name: Test
    network: [example.com]
    run: |
      wget -q -T 5 -O /dev/null http://example.org || true
      echo '<testsuite><testcase name="a"/><testcase name="b" file="b.py"><failure message="wrong">at line 1</failure></testcase></testsuite>' > r.xml
      echo built > app; echo to stderr >&2; exit 3
    keep: [app]
    reports: [r.xml]
  - run: echo never
`)
	var out, errors bytes.Buffer
	if code := command([]string{"run", "--json", project}, &out, &errors); code != exitFailed || errors.Len() > 0 {
		t.Fatalf("%d %s %s", code, &out, &errors)
	}
	at := bytes.LastIndexByte(bytes.TrimSpace(out.Bytes()), '\n') + 1
	matches(t, "the log of a real run", "log_line", out.Bytes()[:at])
	matches(t, "the result of a real run", "result_line", out.Bytes()[at:])
	for _, part := range []string{`"blocked":[`, `"failures":[`, `"sha256":`, `"source":"stderr"`, `"status":"skipped"`, `"image_checksum":`} {
		if !strings.Contains(out.String(), part) {
			t.Errorf("the run has no %s", part)
		}
	}
	out.Reset()
	command([]string{"show", "--json", "--log"}, &out, &errors)
	at = bytes.LastIndexByte(bytes.TrimSpace(out.Bytes()), '\n') + 1
	matches(t, "the saved log", "log_line", out.Bytes()[:at])
	matches(t, "the saved result", "result_line", out.Bytes()[at:])
}
