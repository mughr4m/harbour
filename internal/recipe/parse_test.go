// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"errors"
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
	r, err := Parse([]byte(example))
	if err != nil {
		t.Fatal(err)
	}
	if r.Image != "docker.io/library/python:3.13" || len(r.Steps) != 2 || r.Limits != DefaultLimits {
		t.Fatalf("unexpected recipe: %+v", r)
	}
	if len(r.Steps[0].Network) != 2 || len(r.Steps[1].Network) != 0 {
		t.Fatal("the sites of one step must not reach the next")
	}
	again, _ := Parse([]byte(example))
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
`))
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
`))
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

func TestMistakes(t *testing.T) {
	head := "version: 1\nimage: debian:13\n"
	step := "steps: [{run: ls}]\n"
	for name, test := range map[string]struct{ code, text string }{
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
		"two tools":        {"several-tools", "version: 1\ntools: {python: \"3.13\", node: \"22\"}\n" + step},
		"both":             {"image-and-tools", head + "tools: {node: \"22\"}\n" + step},
		"planned":          {"planned-key", head + "matrix: {}\n" + step},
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
		"kept outside":     {"wrong-file", head + "steps: [{run: ls, keep: [../x]}]\n"},
		"kept text":        {"wrong-type", head + "steps: [{run: ls, keep: dist}]\n"},
		"not a map":        {"wrong-type", "- a\n"},
		"too large":        {"too-large", strings.Repeat("#", maxSize+1)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(test.text))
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
		r, err := Parse(data)
		if took := time.Since(start); took > time.Second {
			t.Fatalf("reading %d bytes took %v", len(data), took)
		}
		if (r == nil) == (err == nil) {
			t.Fatal("a recipe or an error is expected, never both")
		}
	})
}
