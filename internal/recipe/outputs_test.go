// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const buildPart = `version: 1
inputs: {FROM: {default: x}}
steps:
  - {name: Read, run: a, outputs: {VERSION: , COUNT: {type: number}}}
  - {name: Pack, run: b, env: {TAG: {from: Read, output: VERSION}}, outputs: {FILE: }}
`

const publishPart = `version: 1
inputs:
  VERSION:
  COUNT: {type: number, default: 1}
  CHANNEL: {options: [stable, beta], default: beta}
steps:
  - {name: One, run: c}
  - {name: Two, run: d, needs: []}
`

func readOutputRecipe(steps string) (*Recipe, error) {
	parts := ""
	for _, name := range []string{"build", "publish"} { // An unused part would be a mistake.
		if strings.Contains(steps, "use: "+name) {
			parts += name + ": " + name[:1] + ".yml, "
		}
	}
	if parts != "" {
		parts = "parts: {" + parts + "}\n"
	}
	return Parse([]byte("version: 1\nimage: debian:13\nenv: {TAG: recipe, VERSION: recipe}\n"+parts+"steps:\n"+steps), files{"b.yml": buildPart, "p.yml": publishPart})
}

func TestOutputs(t *testing.T) {
	r, err := readOutputRecipe(`  - {name: Web, use: build}
  - {name: Choose, run: e, needs: [], outputs: {CHANNEL: {options: [beta]}, NUMBER: {type: number}}}
  - {name: Up, use: publish, needs: [Web, Choose], with: {VERSION: {from: Web}, COUNT: {from: Choose, output: NUMBER}, CHANNEL: {from: Choose}}}
  - {name: Last, run: f, env: {TAG: {from: Web, output: FILE}, B: b}}
`)
	if err != nil {
		t.Fatal(err)
	}
	step := map[string]Step{}
	for _, one := range r.Steps {
		step[one.Name] = one
	}
	up := map[string]Value{"VERSION": {"Web: Read", "VERSION"}, "COUNT": {"Choose", "NUMBER"}, "CHANNEL": {"Choose", "CHANNEL"}}
	for name, want := range map[string]map[string]Value{
		"Web: Read": nil, "Web: Pack": {"TAG": {"Web: Read", "VERSION"}}, "Up: One": up, "Up: Two": up, "Last": {"TAG": {"Web: Pack", "FILE"}},
	} {
		if got := step[name].Values; !reflect.DeepEqual(got, want) {
			t.Errorf("%s gets %v, want %v", name, got, want)
		}
		for variable := range want {
			if value, fixed := step[name].Env[variable]; fixed {
				t.Errorf("%s: %s also has the value %q", name, variable, value)
			}
		}
	}
	if got := step["Web: Read"].Outputs; !reflect.DeepEqual(got, []Output{{Name: "VERSION", Type: "text"}, {Name: "COUNT", Type: "number"}}) {
		t.Errorf("%+v", got)
	}
	if step["Last"].Env["B"] != "b" || step["Choose"].Env["TAG"] != "recipe" {
		t.Errorf("%v %v", step["Last"].Env, step["Choose"].Env)
	}
	parts, err := Parts([]byte("version: 1\nimage: debian:13\nparts: {build: b.yml}\nsteps: [{use: build}]"), files{"b.yml": buildPart})
	if err != nil || len(parts[0].Outputs) != 3 {
		t.Errorf("%+v %v", parts, err)
	}
}

// A list of values must not bring back the variable that a step takes.
func TestOutputWinsOverAList(t *testing.T) {
	r, err := Parse([]byte("version: 1\nimage: debian:13\nenv: {A: [x, y]}\nsteps: [{name: One, run: a, outputs: {A: }}, {run: b, env: {A: {from: One}}}]"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if value, fixed := r.For(r.Versions[0]).Steps[1].Env["A"]; fixed {
		t.Errorf("the variable is %q", value)
	}
}

func TestWrongOutputs(t *testing.T) {
	const from = "  - {name: One, run: a, outputs: {VERSION: , LEVEL: {type: number}}}\n"
	for name, test := range map[string]struct{ code, steps, message string }{
		"no such step":      {"wrong-from", from + "  - {run: b, env: {A: {from: Two}}}", `"Two", which is not a step above it`},
		"later step":        {"wrong-from", "  - {name: Zero, run: b, env: {A: {from: One, output: VERSION}}}\n" + from, "not a step above it"},
		"itself":            {"wrong-from", "  - {name: Zero, run: b, outputs: {A: }, env: {A: {from: Zero}}}", "not a step above it"},
		"no such output":    {"wrong-from", from + "  - {run: b, env: {A: {from: One, output: VERSON}}}", `Did you mean "VERSION"?`},
		"no output":         {"wrong-from", "  - {name: One, run: a}\n  - {run: b, env: {A: {from: One}}}", `Add "outputs: {A: {type: text}}" to it.`},
		"does not wait":     {"wrong-from", from + "  - {name: Two, run: b, needs: [], env: {A: {from: One, output: VERSION}}}", `Add "One" to the "needs" of "Two".`},
		"wrong type":        {"wrong-from", from + "  - {use: publish, with: {VERSION: a, COUNT: {from: One, output: VERSION}}}", "not possible for the input COUNT"},
		"wrong options":     {"wrong-from", from + "  - {use: publish, with: {VERSION: a, CHANNEL: {from: One, output: VERSION}}}", "not possible for the input CHANNEL"},
		"inside a part":     {"wrong-from", "  - {name: Web, use: build}\n  - {run: b, env: {A: {from: 'Web: Read', output: VERSION}}}", "not a step above it"},
		"unknown to a part": {"wrong-from", "  - {name: Web, use: build}\n  - {run: b, env: {A: {from: Web}}}", "It has: VERSION, COUNT, FILE."},
		"on a part":         {"use-and-more", "  - {use: build, outputs: {A: }}", ""},
		"no from":           {"wrong-from", from + "  - {run: b, env: {A: {output: VERSION}}}", ""},
		"other key":         {"unknown-key", from + "  - {run: b, env: {A: {from: One, output: VERSION, outputs: a}}}", ""},
		"empty":             {"wrong-type", "  - {run: a, outputs: {}}", ""},
		"a default":         {"unknown-key", "  - {run: a, outputs: {A: {default: b}}}", ""},
		"a wrong name":      {"wrong-variable", "  - {run: a, outputs: {A-B: }}", ""},
		"in the recipe":     {"wrong-type", "  - {run: a}\nname: a", ""},
	} {
		text := test.steps
		_, err := readOutputRecipe(text)
		if name == "in the recipe" {
			_, err = Parse([]byte("version: 1\nimage: debian:13\nenv: {A: {from: One}}\nsteps: [{run: a}]"), nil)
		}
		var problems Problems
		if !errors.As(err, &problems) || problems[0].Code != test.code || !strings.Contains(problems.Error(), test.message) {
			t.Errorf("%s: want %s with %q, got %v", name, test.code, test.message, err)
		}
	}
	twice := "version: 1\nsteps: [{name: One, run: a, outputs: {A: }}, {name: Two, run: b, outputs: {A: }}]"
	if problems := readPart(twice); len(problems) != 1 || problems[0].Code != "repeated-output" {
		t.Errorf("%v", problems)
	}
	hidden := "version: 1\ninputs: {A: }\nsteps: [{name: One, run: a, outputs: {B: }}, {name: Two, run: b, env: {A: {from: One, output: B}}}]"
	if problems := readPart(hidden); len(problems) != 1 || problems[0].Code != "hidden-input" {
		t.Errorf("%v", problems)
	}
}

func TestOutputCheck(t *testing.T) {
	for _, test := range []struct {
		output Output
		value  string
		fits   bool
	}{
		{Output{Type: "text"}, "", true},
		{Output{Type: "text"}, "$(rm -rf /); `x`", true},
		{Output{Type: "text"}, "a\x00b", false},
		{Output{Type: "text"}, "\xff", false},
		{Output{Type: "text"}, strings.Repeat("a", maxInput), true},
		{Output{Type: "text"}, strings.Repeat("a", maxInput+1), false},
		{Output{Type: "number"}, "-12", true},
		{Output{Type: "number"}, "1.5", false},
		{Output{Type: "number"}, "", false},
		{Output{Type: "bool"}, "true", true},
		{Output{Type: "bool"}, "True", false},
		{Output{Type: "text", Options: []string{"a", "b"}}, "b", true},
		{Output{Type: "text", Options: []string{"a", "b"}}, "c", false},
	} {
		if err := test.output.Check(test.value); (err == nil) != test.fits {
			t.Errorf("%+v %.20q: %v", test.output, test.value, err)
		}
	}
}
