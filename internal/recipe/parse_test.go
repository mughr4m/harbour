// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const example = `version: 1
tools:
  python: "3.13"
steps:
  - name: Install
    network: [pypi.org, files.pythonhosted.org]
    run: pip install -e '.[dev]'
  - name: Test
    run: pytest
`

func TestExample(t *testing.T) {
	r, err := Parse([]byte(example), nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Image != "docker.io/library/python:3.13" || len(r.Steps) != 2 || r.Limits != DefaultLimits {
		t.Fatalf("unexpected recipe: %+v", r)
	}
	if len(r.Steps[0].Network) != 2 || len(r.Steps[1].Network) != 0 {
		t.Fatal("the sites of one step must not reach the next")
	}
	again, _ := Parse([]byte(example), nil)
	if r.Checksum() != again.Checksum() {
		t.Fatal("the checksum is not stable")
	}
}

func TestValues(t *testing.T) {
	r, err := Parse([]byte(`version: 1
name: Shop
image: debian:13
limits: {cpus: 2, memory: 512MB, disk: 3GB, time: 1h30m}
env: {A: one, B: 2}
network: [Example.org]
history: true
steps:
  - run: "true"
  - name: Own
    run: "true"
    dir: packages/../web
    env: {B: three, C: }
    network: []
    root: True
    time: 90s
    keep: [dist/*.whl]
    reports: ["**/junit.xml"]
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Image != "docker.io/library/debian:13" || !r.History || r.Limits != (Limits{2, 512 << 20, 3 << 30, 90 * time.Minute}) {
		t.Fatalf("unexpected recipe: %+v", r)
	}
	first, own := r.Steps[0], r.Steps[1]
	if first.Name != "Step 1" || first.Env["B"] != "2" || len(first.Network) != 1 || first.Network[0].Host != "example.org" {
		t.Fatalf("defaults were not applied: %+v", first)
	}
	if own.Dir != "web" || own.Env["A"] != "one" || own.Env["B"] != "three" || len(own.Network) != 0 || !own.Root || own.Time != 90*time.Second {
		t.Fatalf("the step's own values were not applied: %+v", own)
	}
	if own.Keep[0] != "web/dist/*.whl" || own.Reports[0] != "web/**/junit.xml" {
		t.Fatalf("patterns must start in the step's folder: %v %v", own.Keep, own.Reports)
	}
	if first.Env["B"] != "2" {
		t.Fatal("one step changed the variables of another")
	}
}

func TestFiveMistakesAtOnce(t *testing.T) {
	_, err := Parse([]byte(`version: 2
imge: debian:13
limits: {memory: lots}
steps:
  - name: Test
    run: "true"
  - name: Test
    run: "true"
    dir: ../other
`), nil)
	var problems Problems
	if !errors.As(err, &problems) {
		t.Fatal(err)
	}
	for _, code := range []string{"unsupported-version", "unknown-key", "wrong-size", "repeated-name", "wrong-folder"} {
		i := slices.IndexFunc(problems, func(p Problem) bool { return p.Code == code })
		if i < 0 {
			t.Errorf("%s is missing from %v", code, problems)
		} else if problems[i].Line < 1 || problems[i].Fix == "" {
			t.Errorf("%s has no line or fix", code)
		}
	}
	if !strings.Contains(err.Error(), `Did you mean "image"?`) {
		t.Error("the closest key was not suggested")
	}
}

type mistake struct{ code, text string }

func mistakes() map[string]mistake {
	head := "version: 1\nimage: debian:13\n"
	step := "steps: [{run: ls}]\n"
	return map[string]mistake{
		"empty":            {"empty", ""},
		"syntax":           {"syntax", "version: [1"},
		"two documents":    {"several-documents", head + step + "---\n" + head + step},
		"alias":            {"alias", head + "env: &a {A: b}\nsteps: [{run: ls, env: *a}]\n"},
		"tag":              {"tag", head + "steps: [{run: !!binary aGk=}]\n"},
		"no steps":         {"missing-steps", head},
		"empty steps":      {"missing-steps", head + "steps: []\n"},
		"no command":       {"missing-run", head + "steps: [{name: A}]\n"},
		"no image":         {"missing-image", "version: 1\n" + step},
		"image option":     {"wrong-image", "version: 1\nimage: --privileged\n" + step},
		"local image":      {"wrong-image", "version: 1\nimage: 192.168.1.1:5000/x\n" + step},
		"own image":        {"wrong-image", "version: 1\nimage: localhost/x\n" + step},
		"unquoted version": {"unquoted-number", "version: 1\ntools: {python: 3.10}\n" + step},
		"two systems":      {"different-systems", "version: 1\ntools: {python: \"3.13-bookworm\", node: \"22-trixie\"}\n" + step},
		"alpine tool":      {"different-systems", "version: 1\ntools: {python: \"3.13\", node: [\"22\", \"22-alpine\"]}\n" + step},
		"both":             {"image-and-tools", head + "tools: {node: \"22\"}\n" + step},
		"planned":          {"planned-key", head + "matrix: {}\n" + step},
		"same name":        {"repeated-name", head + "steps: [{run: ls, name: A}, {run: ls, name: A}]\n"},
		"repeated":         {"repeated-key", head + "image: debian:12\n" + step},
		"web address":      {"wrong-site", head + "steps: [{run: ls, network: [\"https://pypi.org\"]}]\n"},
		"number address":   {"wrong-site", head + "steps: [{run: ls, network: [10.0.0.1]}]\n"},
		"every site":       {"wrong-site", head + "steps: [{run: ls, network: [\"*.com\"]}]\n"},
		"local name":       {"wrong-site", head + "steps: [{run: ls, network: [localhost]}]\n"},
		"variable":         {"wrong-variable", head + "env: {\"A=B\": c}\n" + step},
		"history":          {"wrong-type", head + "history: 50\nsteps: [{run: ls}]\n"},
		"root":             {"wrong-type", head + "steps: [{run: ls, root: maybe}]\n"},
		"absolute folder":  {"wrong-folder", head + "steps: [{run: ls, dir: /etc}]\n"},
		"name with escape": {"wrong-name", head + "steps: [{run: ls, name: \"a\\e[2J\"}]\n"},
		"time":             {"wrong-time", head + "limits: {time: 0s}\n" + step},
		"need as text":     {"wrong-type", head + "steps: [{run: ls, name: A}, {run: ls, needs: A}]\n"},
		"unknown need":     {"wrong-need", head + "steps: [{run: ls, name: A}, {run: ls, needs: [B]}]\n"},
		"later need":       {"wrong-need", head + "steps: [{run: ls, needs: [B]}, {run: ls, name: B}]\n"},
		"own need":         {"wrong-need", head + "steps: [{run: ls, name: A, needs: [A]}]\n"},
		"other sites":      {"different-networks", head + "steps: [{run: ls, network: [a.org]}, {run: ls, needs: []}]\n"},
		"other sites far":  {"different-networks", head + "steps: [{run: ls, name: A}, {run: ls, name: B, needs: [A], network: [a.org]}, {run: ls, name: C, needs: [A]}]\n"},
		"one report":       {"same-report", head + "steps: [{run: ls, reports: [a/r.xml]}, {run: ls, needs: [], reports: [\"**/r.xml\"]}]\n"},
		"empty list":       {"wrong-list", "version: 1\ntools: {node: []}\n" + step},
		"same value twice": {"repeated-value", "version: 1\ntools: {node: [\"22\", \"22\"]}\n" + step},
		"unquoted value":   {"unquoted-number", "version: 1\ntools: {python: [3.10, 3.11]}\n" + step},
		"wrong version":    {"wrong-version", "version: 1\ntools: {node: [\"22\", \"-x\"]}\n" + step},
		"local image too":  {"wrong-image", "version: 1\nimage: [debian:13, localhost/x]\n" + step},
		"list in a step":   {"wrong-type", head + "steps: [{run: ls, env: {A: [b, c]}}]\n"},
		"list in a list":   {"wrong-type", head + "env: {A: [[b], c]}\n" + step},
		"long value":       {"wrong-list", head + "env: {A: [" + strings.Repeat("b", 51) + "]}\n" + step},
		"tool and env":     {"repeated-key", "version: 1\ntools: {node: [\"22\"]}\nenv: {node: [a]}\n" + step},
		"21 versions":      {"too-many-versions", head + "env: {A: [a, b, c], B: [a, b, c, d, e, f, g]}\n" + step},
		"a million":        {"too-many-versions", head + "env: {X1: [a,b,c,d,e,f,g,h,i,j], X2: [a,b,c,d,e,f,g,h,i,j], X3: [a,b,c,d,e,f,g,h,i,j], X4: [a,b,c,d,e,f,g,h,i,j], X5: [a,b,c,d,e,f,g,h,i,j], X6: [a,b,c,d,e,f,g,h,i,j]}\n" + step},
		"fail fast alone":  {"wrong-fail-fast", head + "fail_fast: true\n" + step},
		"fail fast value":  {"wrong-type", head + "env: {A: [b, c]}\nfail_fast: 3\n" + step},
		"empty if":         {"wrong-type", head + "steps: [{run: ls, if: {}}]\n"},
		"if outside":       {"wrong-file", head + "steps: [{run: ls, if: {changed: [../a]}}]\n"},
		"if on a part":     {"use-and-more", head + "parts: {a: a.yml}\nsteps: [{use: a, if: {branch: [main]}}]\n"},
		"exclude alone":    {"wrong-exclude", head + "exclude: [{A: b}]\n" + step},
		"exclude all":      {"wrong-exclude", head + "env: {A: [b, c]}\nexclude: [{A: b}, {A: c}]\n" + step},
		"exclude nothing":  {"wrong-exclude", head + "env: {A: [b, c]}\nexclude: [{}]\n" + step},
		"exclude unknown":  {"wrong-exclude", head + "env: {A: [b, c]}\nexclude: [{A: d}]\n" + step},
		"exclude key":      {"unknown-key", head + "env: {A: [b, c]}\nexclude: [{B: b}]\n" + step},
		"kept outside":     {"wrong-file", head + "steps: [{run: ls, keep: [../x]}]\n"},
		"kept text":        {"wrong-type", head + "steps: [{run: ls, keep: dist}]\n"},
		"not a map":        {"wrong-type", "- a\n"},
		"too large":        {"too-large", strings.Repeat("#", maxSize+1)},
	}
}

func TestMistakes(t *testing.T) {
	for name, test := range mistakes() {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(test.text), nil)
			var problems Problems
			if !errors.As(err, &problems) || !slices.ContainsFunc(problems, func(p Problem) bool { return p.Code == test.code }) {
				t.Fatalf("want %s, got %v", test.code, err)
			}
		})
	}
}

func TestSiteAllows(t *testing.T) {
	for _, test := range []struct {
		site, host string
		port       int
		want       bool
	}{
		{"pypi.org", "pypi.org", 443, true},
		{"pypi.org", "PyPI.org.", 80, true},
		{"pypi.org", "pypi.org", 22, false},
		{"pypi.org", "evil-pypi.org", 443, false},
		{"pypi.org", "a.pypi.org", 443, false},
		{"pypi.org", "pypi.org.evil.com", 443, false},
		{"*.example.org", "a.b.example.org", 443, true},
		{"*.example.org", "example.org", 443, false},
		{"*.example.org", "badexample.org", 443, false},
		{"example.org:8443", "example.org", 8443, true},
		{"example.org:8443", "example.org", 443, false},
	} {
		site, err := ParseSite(test.site)
		if err != nil {
			t.Fatal(err)
		}
		if got := site.Allows(test.host, test.port); got != test.want {
			t.Errorf("%s allows %s:%d = %v", test.site, test.host, test.port, got)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(example))
	f.Add([]byte("a: &a [*a]"))
	f.Add([]byte("? {}\n: 1"))
	f.Fuzz(func(t *testing.T, data []byte) {
		start := time.Now()
		r, err := Parse(data, nil)
		if took := time.Since(start); took > time.Second {
			t.Fatalf("reading %d bytes took %v", len(data), took)
		}
		if (r == nil) == (err == nil) {
			t.Fatal("a recipe or an error is expected, never both")
		}
	})
}

func TestNeeds(t *testing.T) {
	r, err := Parse([]byte(`version: 1
image: debian:13
steps:
  - {name: Install, run: a, network: [a.org, b.org]}
  - {name: Tools, run: a, needs: [], network: [b.org, a.org, a.org]}
  - {name: Lint, run: a, needs: [Install, Install], reports: [lint.xml], network: [a.org, b.org]}
  - {name: Test, run: a, needs: [Install, Tools], reports: [test.xml], network: [a.org, b.org]}
  - {name: Build, run: a, reports: [test.xml]}
  - {name: Pack, run: a}
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, step := range r.Steps {
		got = append(got, strings.Join(step.Needs, "+"))
	}
	if want := []string{"", "", "Install", "Install+Tools", "Lint+Test", "Build"}; !slices.Equal(got, want) {
		t.Errorf("needs %q, want %q", got, want)
	}
	if got := r.Width(); got != 2 {
		t.Errorf("%d at the same time, want 2", got)
	}
}

func TestWidth(t *testing.T) {
	for want, test := range map[int][]string{
		1: {"", "A", "B", "C"},
		2: {"", "A", "-", "C", "D"}, // Two chains of different length.
		3: {"", "A", "A", "A", "BCD"},
		4: {"", "-", "A", "A", "B", "B"},
	} {
		r := &Recipe{}
		for i, needs := range test {
			step := Step{Name: string(rune('A' + i))}
			for _, name := range strings.Trim(needs, "-") {
				step.Needs = append(step.Needs, string(name))
			}
			r.Steps = append(r.Steps, step)
		}
		if got := r.Width(); got != want {
			t.Errorf("%v: %d, want %d", test, got, want)
		}
	}
}

// Reading stops soon after the last mistake that is shown. The number of
// allocations shows this on every computer, also on a busy one.
func TestManyWrongNeedsAreFast(t *testing.T) {
	var text strings.Builder
	text.WriteString("version: 1\nimage: debian:13\nsteps:\n")
	for i := range maxSteps {
		fmt.Fprintf(&text, "- {run: a, name: %s%d, needs: [", strings.Repeat("a", 36), i)
		for j := range maxSteps - 50 {
			fmt.Fprintf(&text, "%s%d,", strings.Repeat("b", 38), 10+j)
		}
		text.WriteString("]}\n")
	}
	if text.Len() > maxSize {
		t.Fatalf("the recipe has %d bytes, so it was not read", text.Len())
	}
	if _, err := Parse([]byte(text.String()), nil); err == nil {
		t.Fatal("wrong needs were accepted")
	}
	if got := testing.AllocsPerRun(1, func() { _, _ = Parse([]byte(text.String()), nil) }); got > 50_000 {
		t.Errorf("%.0f allocations", got)
	}
}

func TestVersions(t *testing.T) {
	r, err := Parse([]byte(`version: 1
tools: {python: ["3.12", "3.13"]}
env: {DB: [postgres, sqlite], MODE: test}
exclude: [{python: "3.12", DB: sqlite}]
steps:
  - {run: a}
  - {run: b, env: {DB: own}}
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, v := range r.Versions {
		names = append(names, v.Name)
	}
	if want := []string{"python 3.12, DB=postgres", "python 3.13, DB=postgres", "python 3.13, DB=sqlite"}; !slices.Equal(names, want) || r.Image != "" {
		t.Fatalf("%q, image %q", names, r.Image)
	}
	last := r.Versions[2]
	if !last.Has("3.13") || !last.Has("python 3.13, DB=sqlite") || last.Has("3.1") || last.Has("postgres") {
		t.Error("a version is found by its name or by one of its whole values")
	}
	one := r.For(last)
	if one.Image != "docker.io/library/python:3.13" || len(one.Versions) != 0 || one.Steps[0].Env["DB"] != "sqlite" || one.Steps[0].Env["MODE"] != "test" || one.Steps[1].Env["DB"] != "own" {
		t.Errorf("%+v", one)
	}
	if r.Steps[0].Env["DB"] != "" || r.For(r.Versions[0]).Steps[0].Env["DB"] != "postgres" {
		t.Error("one version changed another")
	}
	if one.Checksum() == r.For(r.Versions[1]).Checksum() {
		t.Error("two versions have the same checksum")
	}
}

func TestListOfImages(t *testing.T) {
	r, err := Parse([]byte("version: 1\nimage: [debian:12, ghcr.io/a/b:1]\nsteps: [{run: ls}]\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if v := r.Versions; len(v) != 2 || v[0].Name != "debian:12" || v[0].Image != "docker.io/library/debian:12" || v[1].Image != "ghcr.io/a/b:1" {
		t.Errorf("%+v", v)
	}
}

func TestSchedule(t *testing.T) {
	for text, want := range map[string]string{
		`every  6H`: "every 6h", `"0 2 * * *"`: "0 2 * * *", `0 2 * * *`: "0 2 * * *",
		`daily`: "", `"* 25 * * *"`: "", `[every 6h]`: "", `""`: "", `6`: "",
	} {
		r, err := Parse([]byte(example+"schedule: "+text+"\n"), nil)
		if (err == nil) != (want != "") || err == nil && r.Schedule != want {
			t.Errorf("%s: %+v %v", text, r, err)
		}
	}
}

func TestSeveralTools(t *testing.T) {
	const python, node, ruby = "docker.io/library/python:", "docker.io/library/node:", "docker.io/library/ruby:"
	for tools, want := range map[string][]string{
		`{python: "3.13"}`:                                  {python + "3.13"},
		`{python: "3.13", node: "22"}`:                      {python + "3.13-trixie", node + "22-trixie"},
		`{node: "22-slim", python: "3.13"}`:                 {node + "22-trixie-slim", python + "3.13-trixie"},
		`{ruby: "3.4", python: "3.8-bookworm", node: "18"}`: {ruby + "3.4-bookworm", python + "3.8-bookworm", node + "18-bookworm"},
		`{node: slim, ruby: "3.4-slim"}`:                    {node + "trixie-slim", ruby + "3.4-slim-trixie"},
		`{node: 22-bookworm-slim, go: "1.27"}`:              {node + "22-bookworm-slim", "docker.io/library/golang:1.27-bookworm"},
		`{python: latest, node: trixie}`:                    {python + "trixie", node + "trixie"},
	} {
		read, err := Parse([]byte("version: 1\ntools: "+tools+"\nsteps: [{run: ls}]\n"), nil)
		if err != nil {
			t.Errorf("%s: %v", tools, err)
			continue
		}
		if got := append([]string{read.Image}, read.MoreImages...); !slices.Equal(got, want) {
			t.Errorf("%s: %v", tools, got)
		}
	}
}

func TestVersionsOfTwoTools(t *testing.T) {
	read, err := Parse([]byte("version: 1\ntools:\n  python: [\"3.12\", \"3.13\"]\n  go: \"1.27\"\n  node: [\"22\", \"24\"]\nsteps: [{run: ls}]\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if read.Image != "" || read.MoreImages != nil || len(read.Versions) != 4 {
		t.Fatalf("%+v", read)
	}
	one := read.For(read.Versions[1])
	if read.Versions[1].Name != "python 3.12, node 24" || one.Image != "docker.io/library/python:3.12-trixie" ||
		!slices.Equal(one.MoreImages, []string{"docker.io/library/golang:1.27-trixie", "docker.io/library/node:24-trixie"}) {
		t.Errorf("%+v", one)
	}
	if first := read.For(read.Versions[0]); first.MoreImages[1] != "docker.io/library/node:22-trixie" {
		t.Errorf("the versions share a list: %+v", first)
	}
}

func TestConditions(t *testing.T) {
	read, err := Parse([]byte("version: 1\nimage: debian:13\nsteps:\n  - {run: a, dir: web, if: {changed: [./src/, '*.json'], branch: [main, 'release/*']}}\n  - {run: b}\n  - {run: c, needs: [Step 1]}\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := read.Steps[0].If; !slices.Equal(got.Changed, []string{"src", "*.json"}) || !slices.Equal(got.Branch, []string{"main", "release/*"}) {
		t.Errorf("%+v", got)
	}
	if read.Steps[1].Named || read.Steps[1].If != nil || !read.Steps[2].Named {
		t.Errorf("%+v", read.Steps)
	}
	part := files{"p.yml": "version: 1\nsteps: [{run: a, if: {changed: [src], branch: [main]}}]"}
	read, err = Parse([]byte("version: 1\nimage: debian:13\nparts: {p: p.yml}\nsteps: [{name: One, use: p, dir: one}, {name: Two, use: p, dir: two}]\n"), part)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"one/src", "two/src"} {
		if got := read.Steps[i].If; got.Changed[0] != want || got.Branch[0] != "main" {
			t.Errorf("the files of a part are in the folder of its step: %+v", got)
		}
	}
}
