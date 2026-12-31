// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"go.yaml.in/yaml/v3"
)

// The schema in docs is for editors. The reader does not use it, so these tests
// give both the same values and compare the answers.

// The schema must accept everything that the reader accepts, without exception.
// The reader also refuses recipes for reasons that a schema cannot express.
var onlyReader = map[string]string{
	"repeated-key":       "a parsed file has each key once",
	"repeated-name":      "compares steps",
	"wrong-from":         "compares steps",
	"repeated-value":     "1 and 01 are the same number and different texts",
	"wrong-need":         "compares steps",
	"different-networks": "compares steps",
	"same-report":        "compares steps",
	"too-many-versions":  "multiplies lists",
	"different-systems":  "compares the versions of the tools",
	"wrong-fail-fast":    "looks for a list in other places",
	"wrong-exclude":      "compares keys and values with the lists",
	"unknown-part":       "compares names",
	"unused-part":        "compares names",
	"wrong-input":        "depends on the part",
	"missing-input":      "depends on the part",
	"syntax":             "is not YAML",
	"empty":              "has no value",
	"several-documents":  "an editor checks each one",
	"alias":              "is gone in a parsed file",
	"tag":                "is gone in a parsed file",
	"too-large":          "counts bytes",
}

// Here the schema finds most mistakes of a kind, and these it does not.
var onlyReaderValues = map[string][]string{
	"unquoted-number":     {"1.0", oneCommit, oneCommit[:12]}, // Whole numbers in JSON.
	"unsupported-version": {"1.0"},
	"wrong-limit":         {"1.0"},
	"wrong-image":         {"True", "localhost/x", "10.0.0.1/x", "192.168.1.1:5000/x", "[debian:13, localhost/x]"},
	"wrong-size":          {"1MB", "128MB", "0GB"}, // The least differs.
	"wrong-time":          {"0s", "25h", "1ms"},
	"wrong-schedule":      {"every 1m", "every 31d", "a b c d e", `"* 25 * * *"`},
	"wrong-site":          {"[a.org:99999]"},
	"wrong-folder":        {"a/../../b.yml"},
	"wrong-file":          {"[a/../../b.yml]", `["a**"]`, `["["]`, `["**/**/**"]`},
	"wrong-part":          {"a/../../b.yml", "https://example.com/a/../b"},
	"wrong-commit":        {"0", "1", "4", "5", "257", "-1", "1.0", "1.5", "3.10", oneCommit[:12]},
	"wrong-name":          {`"` + strings.Repeat("é", 60) + `"`},
	"wrong-list":          {`["` + strings.Repeat("é", 30) + `"]`},
}

// The keys in "exclude" are names of lists, and those in "with" are inputs.
var namedKeys = regexp.MustCompile(`is not a key of ("exclude"|the inputs of )`)

func schemas(t testing.TB) (recipe, part *jsonschema.Resolved) {
	t.Helper()
	load := func(name string) (*jsonschema.Schema, error) {
		data, err := os.ReadFile("../../docs/" + path.Base(name))
		if err != nil {
			return nil, err
		}
		var schema jsonschema.Schema
		return &schema, json.Unmarshal(data, &schema)
	}
	resolve := func(name string) *jsonschema.Resolved {
		schema, err := load(name)
		if err != nil {
			t.Fatal(err)
		}
		resolved, err := schema.Resolve(&jsonschema.ResolveOptions{
			ValidateDefaults: true,
			Loader:           func(uri *url.URL) (*jsonschema.Schema, error) { return load(uri.Path) },
		})
		if err != nil {
			t.Fatal(err)
		}
		return resolved
	}
	return resolve("harbour.schema.json"), resolve("part.schema.json")
}

// parsed is the value that an editor compares with the schema.
func parsed(node *yaml.Node) any {
	switch node.Kind {
	case yaml.MappingNode:
		all := map[string]any{}
		for i := 0; i+1 < len(node.Content); i += 2 {
			all[node.Content[i].Value] = parsed(node.Content[i+1])
		}
		return all
	case yaml.SequenceNode:
		all := []any{}
		for _, item := range node.Content {
			all = append(all, parsed(item))
		}
		return all
	}
	if node.Kind == yaml.AliasNode {
		return parsed(node.Alias)
	}
	var number float64
	switch node.Tag {
	case "!!null":
		return nil
	case "!!bool":
		return strings.EqualFold(node.Value, "true")
	case "!!int", "!!float":
		if node.Decode(&number) == nil {
			return number
		}
	}
	return node.Value
}

// anyPart answers for every file, so that only the text of the recipe counts.
type anyPart struct{}

func (anyPart) File(string) ([]byte, error) {
	return []byte("version: 1\ninputs: {A: {default: b}, SCRIPT: {default: b}}\nsteps: [{run: ls}]\n"), nil
}
func (a anyPart) Stored(Origin) ([]byte, error) { return a.File("") }

func readPart(text string) Problems {
	p := &parser{}
	if document := p.document([]byte(text), "the part"); document != nil {
		p.content(document, &part{})
	}
	return p.problems
}

func readRecipe(text string) Problems {
	var problems Problems
	if _, err := Parse([]byte(text), anyPart{}); err != nil && !errors.As(err, &problems) {
		return Problems{{Code: "not-problems", Message: err.Error()}}
	}
	return problems
}

func accepts(schema *jsonschema.Resolved, text string) error {
	var document yaml.Node
	if yaml.Unmarshal([]byte(text), &document) != nil || len(document.Content) == 0 {
		return nil // An editor reports it before it looks at the schema.
	}
	return schema.Validate(parsed(document.Content[0]))
}

// place is where a value can be. Its text has one %s.
type place struct {
	name, text string
	part       bool
}

// places makes one for each key of the reader, so a new key is tested as well.
func places() map[string]place {
	const image, step = "image: debian:13\n", "steps: [{run: ls}]\n"
	all := map[string]place{}
	add := func(name, text string, part bool) { all[name] = place{name: name, text: text, part: part} }
	keyed := func(prefix string, keys []string, text string, part bool) {
		for _, key := range keys {
			add(prefix+key, fmt.Sprintf(text, key+": %s"), part)
		}
	}

	for _, key := range recipeKeys {
		text := key + ": %s\n"
		for name, line := range map[string]string{"version": "version: 1\n", "image": image, "steps": step} {
			if key != name && (key != "tools" || name != "image") {
				text += line
			}
		}
		add(key, text, false)
	}
	add("parts", "version: 1\n"+image+"parts: %s\nsteps: [{use: node}]\n", false)
	add("exclude", "version: 1\ntools: {python: [\"3.12\", \"3.13\"]}\nenv: {DATABASE: [postgres, sqlite]}\nexclude: %s\n"+step, false)
	add("fail_fast", "version: 1\ntools: {python: [\"3.12\", \"3.13\"]}\nfail_fast: %s\n"+step, false)
	keyed("limits.", limitKeys, "version: 1\n"+image+"limits: {%s}\n"+step, false)
	keyed("tools.", slices.Collect(maps.Keys(toolImages)), "version: 1\ntools: {%s}\n"+step, false)
	add("env.A", "version: 1\n"+image+"env: {A: %s}\n"+step, false)
	add("env.", "version: 1\n"+image+"env: {? %s : a}\n"+step, false)
	add("exclude.python", "version: 1\ntools: {python: [\"3.12\", \"3.13\"]}\nexclude: [{python: %s}]\n"+step, false)
	add("parts.node", "version: 1\n"+image+"parts: {node: %s}\nsteps: [{use: node}]\n", false)
	add("parts.", "version: 1\n"+image+"parts: {? %s : a.yml}\nsteps: [{use: node}]\n", false)
	origin := map[string]string{"git": "https://example.com/a", "commit": strings.Repeat("a", 40), "file": "a.yml"}
	for _, key := range originKeys {
		text := key + ": %s"
		for name, value := range origin {
			if name != key {
				text += ", " + name + ": " + value
			}
		}
		add("parts.node."+key, "version: 1\n"+image+"parts: {node: {"+text+"}}\nsteps: [{use: node}]\n", false)
	}

	for _, key := range append(slices.Clone(stepKeys), "use", "with") {
		// Each key with a command and with a part, where some are not possible.
		with := "run: ls, " + key + ": %s"
		if key == "run" {
			with = "run: %s"
		}
		steps := "steps: [{name: Install, run: ls}, {" + with + "}]\n"
		add("steps."+key, "version: 1\n"+image+steps, false)
		add("part steps."+key, "version: 1\n"+steps, true)
		with = "use: node, " + key + ": %s"
		if key == "use" {
			with = "use: %s"
		}
		add("used."+key, "version: 1\n"+image+"parts: {node: a.yml}\nsteps: [{name: Install, use: node}, {"+with+"}]\n", false)
	}
	keyed("steps.if.", ifKeys, "version: 1\n"+image+"steps: [{run: ls, if: {%s}}]\n", false)
	const from = "steps: [{name: node, run: ls, outputs: {A: }}, {name: Version, run: ls, outputs: {A: , node: , VERSION: }}, "
	keyed("steps.outputs.A.", outputKeys, "version: 1\n"+image+"steps: [{run: ls, outputs: {A: {%s}}}]\n", false)
	add("steps.outputs.A", "version: 1\n"+image+"steps: [{run: ls, outputs: {A: %s}}]\n", false)
	add("steps.outputs.", "version: 1\n"+image+"steps: [{run: ls, outputs: {? %s : {}}}]\n", false)
	add("steps.env.A.from", "version: 1\n"+image+from+"{run: ls, env: {A: {from: %s}}}]\n", false)
	add("steps.env.A.output", "version: 1\n"+image+from+"{run: ls, env: {A: {from: Version, output: %s}}}]\n", false)
	add("steps.env.A", "version: 1\n"+image+"steps: [{run: ls, env: {A: %s}}]\n", false)
	add("with.A", "version: 1\n"+image+"parts: {node: a.yml}\nsteps: [{use: node, with: {A: %s}}]\n", false)

	for _, key := range partKeys {
		text := key + ": %s\n"
		for name, line := range map[string]string{"version": "version: 1\n", "steps": step} {
			if key != name {
				text += line
			}
		}
		add("part "+key, text, true)
	}
	add("part inputs.A", "version: 1\ninputs: {A: %s}\n"+step, true)
	add("part inputs.", "version: 1\ninputs: {? %s : {}}\n"+step, true)
	keyed("part inputs.A.", inputKeys, "version: 1\ninputs: {A: {%s}}\n"+step, true)
	return all
}

// many is a list with a number of items.
func many(item string, n int) string {
	return "[" + strings.TrimSuffix(strings.Repeat(item+", ", n), ", ") + "]"
}

// numbered is a list or a mapping in which every item is different.
func numbered(open, item, closing string, n int) string {
	items := make([]string, n)
	for i := range items {
		items[i] = strings.ReplaceAll(item, "#", strconv.Itoa(i))
	}
	return open + strings.Join(items, ", ") + closing
}

func values() []string {
	all := []string{
		"", "null", "true", "True", "0", "1", "4", `"1"`, `"4"`, `"+4"`, `"256"`, `"257"`, "257", "-1", "1.0", "1.5", "3.10", `"3.12"`, "2026-12-30",
		`""`, `" "`, "a", "A", "node", "A-B", "_x", "1a", "a b", `"a\nb"`, `"a\e[2J"`, `"a\u202eb"`, strings.Repeat("a", 50), strings.Repeat("a", 51),
		strings.Repeat("a", 64), strings.Repeat("a", 65), strings.Repeat("a", 100), strings.Repeat("a", 101), strings.Repeat("a", maxInput), strings.Repeat("a", maxInput+1),
		`"` + strings.Repeat("é", 60) + `"`, `["` + strings.Repeat("é", 30) + `"]`,
		"{}", "{A: b}", "{A: 1.5}", "{A: }", "{A: [b]}", "{A: {}}", "{A-B: c}", "{SCRIPT: test}", "{node: a.yml}", "{a b: a.yml}", "{unknown: a}",
		"[]", "[a]", "[Install]", "[1]", "[true]", "[3.10]", "[null]", `["a", "a"]`, "[[a]]", "[{}]", "[{A: b}]", "[{B: b}]", "[{run: ls}]", "[{run: ls, other: a}]", "[{name: a}]",
		"4GB", "4 GB", "128MB", "1MB", "0GB", "400TB", "1234567MB", "90s", "1h30m", "1.5h", ".5h", "0s", "1ms", "25h", "-5m", "5", "5 m",
		"every 6h", "EVERY  6 H", "every 1m", "every 31d", "every 6x", `"0 2 * * *"`, `"* 25 * * *"`, "a b c d e",
		".", "..", "/etc", "../x", "a/../b", "a/../../b.yml", "./x/", `a\b`, "a.yml", "ci/b.yaml", "a.yml/", "a.txt", "/a.yml",
		`["dist/*.whl"]`, `["**/x"]`, `["a**"]`, `["["]`, `["**/**/**"]`, "[../x]", "[/etc]", "[a/../../b.yml]", `['a\b']`,
		"[pypi.org]", "[PyPI.org]", `["*.a.org"]`, `["*.org"]`, `["a.org:80"]`, `["a.org:+80"]`, `["a.org:0"]`, "[a.org:99999]", `["https://a.org"]`, "[10.0.0.1]", "[localhost]",
		"https://example.com/a/b", "http://example.com/a", "https://me:x@example.com/a", "https://example.com", "https://example.com/a/../b", "https://Example.com/a", "https://example.com/" + strings.Repeat("a", 300),
		oneCommit, `"` + oneCommit + `"`, oneCommit[:12], strings.Repeat("a", 40), strings.Repeat("A", 40), "main",
		"debian:13", "ghcr.io/a/b:1", "localhost/x", "10.0.0.1/x", "192.168.1.1:5000/x", "--privileged", "[debian:12, debian:13]", "[debian:13, localhost/x]", "Debian", "a@sha256:" + strings.Repeat("0", 64),
		"text", "number", "bool", "file", "{git: a}", "{default: a}", "{about: a, type: number, default: 1}", "{options: [a, b]}", "{type: number, default: b}", "{python: \"3.13\", node: \"22\"}", "{changed: [src]}", "{changed: [src], branch: [main]}", "{branch: []}", "{other: [a]}",
		"{from: Install}", "{from: Install, output: node}", "{from: Install, output: a-b}", "{output: node}", "{from: Nothing}",
	}
	// The longest list of each kind, and one more.
	all = append(all, many("{python: \"3.12\"}", maxProduct), many("{python: \"3.12\"}", maxProduct+1))
	for _, limit := range []int{maxVersions, maxFiles, maxSteps} {
		for _, n := range []int{limit, limit + 1} {
			all = append(all, many("Install", n), many("a.org", n), many("{run: ls}", n), numbered("[", "v#", "]", n),
				numbered("{", "A#: {}", "}", n), numbered("{node: a.yml, ", "p#: a.yml", "}", n-1))
		}
	}
	return all
}

func TestSchemaAgrees(t *testing.T) {
	recipeSchema, partSchema := schemas(t)
	var lock sync.Mutex
	usedCodes, usedValues, accepted := map[string]bool{}, map[string]bool{}, map[string]bool{}
	compare := func(name, text, value string, part bool) (fine bool) {
		problems, refused := Problems(nil), error(nil)
		if part {
			problems, refused = readPart(text), accepts(partSchema, text)
		} else {
			problems, refused = readRecipe(text), accepts(recipeSchema, text)
		}
		if len(value) > 60 {
			name = fmt.Sprintf("%.80s... (%d bytes)", name, len(value))
		}
		if len(problems) == 0 && refused != nil {
			t.Errorf("%s: the reader accepts it, and the schema does not: %v", name, refused)
		}
		if len(problems) == 0 || refused != nil {
			return len(problems) == 0
		}
		lock.Lock()
		defer lock.Unlock()
		for _, problem := range problems {
			if onlyReader[problem.Code] != "" {
				usedCodes[problem.Code] = true
			} else if problem.Code == "unknown-key" && namedKeys.MatchString(problem.Message) {
				continue
			} else if slices.Contains(onlyReaderValues[problem.Code], value) {
				usedValues[problem.Code+value] = true
			} else {
				t.Errorf("%s: the schema accepts it, and the reader does not: %s, %s", name, problem.Code, problem.Message)
			}
		}
		return false
	}

	all, values := places(), values()
	var group sync.WaitGroup
	for name, place := range all {
		group.Go(func() {
			fine := false
			for _, value := range values {
				fine = compare(name+": "+value, strings.Replace(place.text, "%s", value, 1), value, place.part) || fine
			}
			lock.Lock()
			defer lock.Unlock()
			accepted[name] = fine
		})
	}
	group.Wait()
	for name, test := range mistakes() {
		value := test.text
		if _, after, found := strings.Cut(test.text, "image: "); found {
			value, _, _ = strings.Cut(after, "\n")
		}
		if test.code == "wrong-time" {
			value = "0s"
		}
		compare(name, test.text, value, false)
	}
	// Otherwise the text around a value could be wrong, and nothing would be compared.
	for name := range all {
		impossible := strings.HasPrefix(name, "used.") && !slices.Contains(useKeys, name[5:]) || name == "steps.use" || name == "steps.with" || name == "part steps.with" || name == "part steps.use"
		if accepted[name] == impossible {
			t.Errorf("%s: a value was accepted: %v", name, accepted[name])
		}
	}
	for code := range onlyReader {
		if !usedCodes[code] && !slices.Contains([]string{"missing-input", "too-large"}, code) {
			t.Errorf("the schema finds every %s, so it is no exception", code)
		}
	}
	for code, values := range onlyReaderValues {
		for _, value := range values {
			if !usedValues[code+value] {
				t.Errorf("%s is no exception for %s", value, code)
			}
		}
	}
}

// Every key has a sentence, an example that the reader accepts, and the default
// that the reader uses. The reference page names it.
func TestSchemaFields(t *testing.T) {
	page, err := os.ReadFile("../../docs/recipe.md")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../docs/harbour.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	at := func(keys ...string) map[string]any {
		node := any(root)
		for _, key := range keys {
			object, _ := node.(map[string]any)
			node = object[key]
		}
		object, _ := node.(map[string]any)
		if object == nil {
			t.Fatalf("the schema has no %v", keys)
		}
		return object
	}
	origin := at("properties", "parts", "additionalProperties")["anyOf"].([]any)[1].(map[string]any)["properties"].(map[string]any)
	all := places()
	for prefix, group := range map[string]struct {
		properties map[string]any
		keys       []string
	}{
		"":                 {at("properties"), recipeKeys},
		"limits.":          {at("properties", "limits", "properties"), limitKeys},
		"tools.":           {at("properties", "tools", "properties"), slices.Collect(maps.Keys(toolImages))},
		"parts.node.":      {origin, originKeys},
		"steps.":           {at("definitions", "step", "properties"), append(slices.Clone(stepKeys), "use", "with")},
		"steps.outputs.A.": {at("definitions", "output", "properties"), outputKeys},
		"steps.env.A.":     {at("definitions", "from", "properties"), fromKeys},
		"steps.if.":        {at("definitions", "step", "properties", "if", "properties"), ifKeys},
		"part ":            {at("definitions", "part", "properties"), partKeys},
		"part inputs.A.":   {at("definitions", "part", "properties", "inputs", "additionalProperties", "properties"), inputKeys},
	} {
		if got, want := slices.Sorted(maps.Keys(group.properties)), slices.Sorted(slices.Values(group.keys)); !slices.Equal(got, want) {
			t.Errorf("%q: the schema has %v, the reader has %v", prefix, got, want)
			continue
		}
		for key, property := range group.properties {
			field := property.(map[string]any)
			if text, _ := field["description"].(string); !strings.HasSuffix(text, ".") {
				t.Errorf("%s%s has no sentence", prefix, key)
			}
			if !strings.Contains(string(page), "`"+key) {
				t.Errorf("docs/recipe.md does not name %s%s", prefix, key)
			}
			examples, _ := field["examples"].([]any)
			if len(examples) == 0 {
				t.Errorf("%s%s has no example", prefix, key)
			}
			if value, ok := field["default"]; ok {
				examples = append(examples, value)
			}
			place := all[prefix+key]
			if key == "use" || key == "with" {
				place = all["used."+key]
			}
			for _, example := range examples {
				value, _ := json.Marshal(example)
				text := strings.Replace(place.text, "%s", string(value), 1)
				problems := readRecipe(text)
				if place.part {
					problems = readPart(text)
				}
				if len(problems) > 0 {
					t.Errorf("%s%s: the reader refuses the example or default %s: %v", prefix, key, value, problems)
				}
			}
		}
	}

	limits := map[string]any{}
	for key, property := range at("properties", "limits", "properties") {
		limits[key] = property.(map[string]any)["default"]
	}
	written, _ := json.Marshal(limits)
	r, err := Parse(fmt.Appendf(nil, "version: 1\nimage: debian:13\nlimits: %s\nsteps: [{run: ls}]\n", written), nil)
	if err != nil || r.Limits != DefaultLimits {
		t.Errorf("the defaults of the limits differ: %s, %v", written, err)
	}
}

var fencedYAML = regexp.MustCompile("(?ms)^```yaml\n(version: 1\n.*?)^```$")

// The complete recipes and the lock file in the documents, and Harbour's own recipe.
func TestSchemaDocuments(t *testing.T) {
	recipeSchema, partSchema := schemas(t)
	page, err := os.ReadFile("../../docs/recipe.md")
	if err != nil {
		t.Fatal(err)
	}
	own, err := os.ReadFile("../../harbour.yml")
	if err != nil {
		t.Fatal(err)
	}
	texts := []string{string(own)}
	for _, match := range fencedYAML.FindAllStringSubmatch(string(page), -1) {
		texts = append(texts, match[1])
	}
	if len(texts) < 5 {
		t.Fatalf("only %d recipes were found", len(texts))
	}
	locks := 0
	for _, text := range texts {
		if strings.Contains(text, "\nimages:") {
			locks++
			if _, err := ParseLock([]byte(text)); err != nil {
				t.Errorf("the reader refuses this lock file: %v\n%s", err, text)
			}
			continue
		}
		schema := recipeSchema
		if strings.Contains(text, "\ninputs:") {
			schema = partSchema
			if problems := readPart(text); len(problems) > 0 {
				t.Errorf("the reader refuses this part: %v\n%s", problems, text)
			}
		}
		if err := accepts(schema, text); err != nil {
			t.Errorf("the schema refuses this: %v\n%s", err, text)
		}
	}
	if locks != 1 {
		t.Errorf("%d examples of a lock file", locks)
	}
}

// The schema must never mark a working recipe as wrong.
func FuzzSchema(f *testing.F) {
	recipeSchema, partSchema := schemas(f)
	f.Add([]byte(example))
	f.Add([]byte(checksPart))
	for _, place := range places() {
		for _, value := range []string{"a", "1", "[a]", "{A: b}", "4GB", "every 6h"} {
			f.Add([]byte(strings.Replace(place.text, "%s", value, 1)))
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		text := string(data)
		if len(readRecipe(text)) == 0 {
			if err := accepts(recipeSchema, text); err != nil {
				t.Errorf("recipe: %v", err)
			}
		}
		if len(readPart(text)) == 0 {
			if err := accepts(partSchema, text); err != nil {
				t.Errorf("part: %v", err)
			}
		}
	})
}
