// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"
)

// files stands for the files of a project.
type files map[string]string

func (f files) File(name string) ([]byte, error) {
	if text, ok := f[name]; ok {
		return []byte(text), nil
	}
	return nil, fs.ErrNotExist
}

func (f files) Stored(origin Origin) ([]byte, error) {
	if text, ok := f[origin.String()]; ok {
		return []byte(text), nil
	}
	return nil, ErrNotStored
}

const checksPart = `version: 1
name: Checks for Node
inputs:
  SCRIPT:
    about: The npm script to run
    options: [test, lint]
  LEVEL: {type: number, default: 2}
  FAST: {type: bool, default: false}
  EXTRA: {default: ""}
steps:
  - name: Install
    network: [registry.npmjs.org]
    run: npm ci
  - name: Run
    env: {OWN: part}
    run: npm run "$SCRIPT"
    keep: [out/*.txt]
    reports: [junit.xml]
`

func TestPart(t *testing.T) {
	r, err := Parse([]byte(`version: 1
image: debian:13
env: {A: recipe, LEVEL: 9}
parts:
  checks: ./ci/../ci/checks.yml
steps:
  - {name: Prepare, run: a}
  - name: Web
    use: checks
    with: {SCRIPT: test, FAST: True}
    dir: packages/web
    network: ["*.npmjs.org"]
  - {name: Pack, run: a}
  - {name: Late, run: a, needs: [Web, Pack]}
`), files{"ci/checks.yml": checksPart})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, step := range r.Steps {
		got = append(got, step.Name+" < "+strings.Join(step.Needs, "+"))
	}
	if want := []string{"Prepare < ", "Web: Install < Prepare", "Web: Run < Web: Install", "Pack < Web: Run", "Late < Web: Run+Pack"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	install, last := r.Steps[1], r.Steps[2]
	if len(install.Network) != 1 || install.Network[0].Host != "registry.npmjs.org" || len(last.Network) != 0 {
		t.Errorf("a step of a part must get only the sites that it names: %v %v", install.Network, last.Network)
	}
	if last.Dir != "packages/web" || last.Keep[0] != "packages/web/out/*.txt" || last.Reports[0] != "packages/web/junit.xml" || last.Part != "ci/checks.yml" {
		t.Errorf("%+v", last)
	}
	if last.Run != `npm run "$SCRIPT"` {
		t.Errorf("an input changed the command: %s", last.Run)
	}
	for name, want := range map[string]string{"A": "recipe", "SCRIPT": "test", "LEVEL": "2", "FAST": "true", "EXTRA": "", "OWN": "part"} {
		if value, ok := last.Env[name]; !ok || value != want {
			t.Errorf("%s is %q, want %q", name, value, want)
		}
	}
	if r.Steps[0].Env["LEVEL"] != "9" || r.Steps[0].Env["SCRIPT"] != "" || r.Steps[3].Part != "" {
		t.Error("the inputs of a part reached another step")
	}
}

// Two uses of one part share its file and nothing else.
func TestPartTwice(t *testing.T) {
	r, err := Parse([]byte(`version: 1
image: debian:13
parts: {echo: echo.yaml}
steps:
  - {name: A, use: echo, with: {TEXT: "a; $(id)"}, needs: []}
  - {name: B, use: echo, with: {TEXT: 3.10}, needs: []}
  - {name: C, use: echo, with: {TEXT: }, needs: [A]}
`), files{"echo.yaml": "version: 1\ninputs: {TEXT: }\nsteps: [{run: echo \"$TEXT\"}, {name: More, run: ls, needs: []}]\n"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, step := range r.Steps {
		got = append(got, fmt.Sprintf("%s < %s = %s", step.Name, strings.Join(step.Needs, "+"), step.Env["TEXT"]))
	}
	want := []string{
		"A: Step 1 <  = a; $(id)", "A: More <  = a; $(id)", "B: Step 1 <  = 3.10", "B: More <  = 3.10",
		"C: Step 1 < A: Step 1+A: More = ", "C: More < A: Step 1+A: More = ",
	}
	if !slices.Equal(got, want) {
		t.Errorf("%q\nwant %q", got, want)
	}
	if r.Width() != 4 {
		t.Errorf("%d at the same time, want 4", r.Width())
	}
}

func TestPartMistakes(t *testing.T) {
	const simple = "version: 1\nsteps: [{run: ls}]\n"
	many := "version: 1\nsteps: [" + strings.Repeat("{run: ls},", 60) + "]\n"
	for name, test := range map[string]struct{ code, file, part, step string }{
		"site":               {"missing-site", "", "version: 1\nsteps: [{run: ls, network: [a.org]}]\n", "use: p"},
		"site with port":     {"missing-site", "", "version: 1\nsteps: [{run: ls, network: [\"a.org:22\"]}]\n", "use: p, network: [a.org]"},
		"wider site":         {"missing-site", "", "version: 1\nsteps: [{run: ls, network: [\"*.a.org\"]}]\n", "use: p, network: [b.a.org]"},
		"administrator":      {"missing-root", "", "version: 1\nsteps: [{run: ls, root: true}]\n", "use: p, root: false"},
		"missing input":      {"missing-input", "", "version: 1\ninputs: {A: {}}\nsteps: [{run: ls}]\n", "use: p"},
		"unknown input":      {"unknown-key", "", "version: 1\ninputs: {SCRIPT: {default: a}}\nsteps: [{run: ls}]\n", "use: p, with: {SCRIPTS: a}"},
		"no inputs":          {"wrong-input", "", simple, "use: p, with: {A: b}"},
		"not a number":       {"wrong-input", "", "version: 1\ninputs: {A: {type: number}}\nsteps: [{run: ls}]\n", "use: p, with: {A: 1.5}"},
		"not a bool":         {"wrong-input", "", "version: 1\ninputs: {A: {type: bool}}\nsteps: [{run: ls}]\n", "use: p, with: {A: yes}"},
		"empty number":       {"wrong-input", "", "version: 1\ninputs: {A: {type: number}}\nsteps: [{run: ls}]\n", "use: p, with: {A: }"},
		"not an option":      {"wrong-input", "", "version: 1\ninputs: {A: {options: [b, c]}}\nsteps: [{run: ls}]\n", "use: p, with: {A: d}"},
		"list for an input":  {"wrong-input", "", "version: 1\ninputs: {A: {}}\nsteps: [{run: ls}]\n", "use: p, with: {A: [b]}"},
		"long input":         {"wrong-input", "", "version: 1\ninputs: {A: {}}\nsteps: [{run: ls}]\n", "use: p, with: {A: " + strings.Repeat("a", maxInput+1) + "}"},
		"input and list":     {"hidden-list", "", "version: 1\ninputs: {LISTED: {default: a}}\nsteps: [{run: ls}]\n", "use: p"},
		"variable and list":  {"hidden-list", "", "version: 1\nsteps: [{run: ls, env: {LISTED: a}}, {run: ls, env: {LISTED: b}}]\n", "use: p"},
		"with and run":       {"use-and-more", "", simple, "use: p, run: ls"},
		"with and env":       {"use-and-more", "", simple, "use: p, env: {A: b}"},
		"with alone":         {"with-alone", "", simple, "use: p}, {run: ls, with: {A: b}"},
		"unknown part":       {"unknown-part", "", simple, "use: q"},
		"unused":             {"unused-part", "", simple, "run: ls"},
		"step inside a part": {"wrong-need", "", simple, "name: A, use: p}, {run: ls, needs: [\"A: Step 1\"]"},
		"same name":          {"repeated-name", "", simple, "name: \"A: Step 1\", run: ls}, {name: A, use: p"},
		"other sites":        {"different-networks", "", "version: 1\nsteps: [{run: ls, network: [a.org]}]\n", "run: ls}, {use: p, needs: [], network: [a.org]"},
		"too many":           {"too-many-steps", "", many, "use: p}, {use: p"},
		"bad default":        {"wrong-input", "ci/p.yml", "version: 1\ninputs: {A: {type: number, default: b}}\nsteps: [{run: ls}]\n", "use: p"},
		"two-line text":      {"wrong-name", "ci/p.yml", "version: 1\ninputs: {A: {about: \"a\\nb\"}}\nsteps: [{run: ls}]\n", "use: p, with: {A: c}"},
		"bad type":           {"wrong-type", "ci/p.yml", "version: 1\ninputs: {A: {type: file}}\nsteps: [{run: ls}]\n", "use: p"},
		"bad input name":     {"wrong-variable", "ci/p.yml", "version: 1\ninputs: {a-b: {}}\nsteps: [{run: ls}]\n", "use: p"},
		"input and variable": {"hidden-input", "ci/p.yml", "version: 1\ninputs: {A: {}}\nsteps: [{run: ls, env: {A: b}}]\n", "use: p, with: {A: c}"},
		"no version":         {"missing-version", "ci/p.yml", "steps: [{run: ls}]\n", "use: p"},
		"image":              {"unknown-key", "ci/p.yml", simple + "image: debian:13\n", "use: p"},
		"limits":             {"unknown-key", "ci/p.yml", simple + "limits: {cpus: 1}\n", "use: p"},
		"another part":       {"unknown-key", "ci/p.yml", simple + "parts: {q: ci/p.yml}\n", "use: p"},
		"use in a part":      {"nested-part", "ci/p.yml", "version: 1\nsteps: [{use: p}]\n", "use: p"},
		"alias":              {"alias", "ci/p.yml", "version: 1\nsteps: [&a {run: ls}, *a]\n", "use: p"},
		"empty":              {"empty", "ci/p.yml", "", "use: p"},
		"syntax":             {"syntax", "ci/p.yml", "version: [1", "use: p"},
		"too large":          {"too-large", "ci/p.yml", strings.Repeat("#", maxSize+1), "use: p"},
		"different networks": {"different-networks", "ci/p.yml", "version: 1\nsteps: [{run: ls, network: [a.org]}, {run: ls, needs: []}]\n", "use: p, network: [a.org]"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte("version: 1\nimage: debian:13\nenv: {LISTED: [a, b]}\nparts: {p: ci/p.yml}\nsteps: [{"+test.step+"}]\n"), files{"ci/p.yml": test.part})
			var problems Problems
			if !errors.As(err, &problems) || !slices.ContainsFunc(problems, func(p Problem) bool { return p.Code == test.code && p.File == test.file }) {
				t.Fatalf("want %s in %q, got %v", test.code, test.file, err)
			}
			// One mistake is reported once, and does not cause others.
			if len(problems) != 1 {
				t.Errorf("%d problems: %v", len(problems), err)
			}
		})
	}
}

// asking notes the files that are asked for, and has none.
type asking struct{ names *[]string }

func (a asking) File(name string) ([]byte, error) {
	*a.names = append(*a.names, name)
	return nil, fs.ErrNotExist
}

func (a asking) Stored(origin Origin) ([]byte, error) {
	*a.names = append(*a.names, origin.String())
	return nil, ErrNotStored
}

func TestPartFiles(t *testing.T) {
	for text, code := range map[string]string{
		"../other.yml": "wrong-part", "/etc/x.yml": "wrong-part", `ci\x.yml`: "wrong-part", "ci/x.txt": "wrong-part", "ci": "wrong-part",
		"ci/missing.yml": "wrong-part", "a/../../x.yml": "wrong-part", "[a]": "wrong-type", "": "missing-value",
	} {
		asked := []string{}
		_, err := Parse([]byte("version: 1\nimage: debian:13\nparts:\n  p: "+text+"\nsteps: [{use: p}]\n"), asking{&asked})
		var problems Problems
		if !errors.As(err, &problems) || len(problems) != 1 || problems[0].Code != code || problems[0].Line != 4 {
			t.Errorf("%q: %v", text, err)
		}
		if want := strings.Contains(text, "missing"); want != (len(asked) == 1) {
			t.Errorf("%q: the files %q were read", text, asked)
		}
	}
}

// The fix for a missing site can be copied into the recipe as it is.
func TestMissingSiteFix(t *testing.T) {
	project := files{"p.yml": "version: 1\nsteps: [{run: ls, network: [\"*.a.org\", b.org]}, {run: ls, network: [b.org, \"c.org:8443\"]}]\n"}
	head := "version: 1\nimage: debian:13\nparts: {p: p.yml}\nsteps:\n- name: A\n  use: p\n"
	_, err := Parse([]byte(head+"  network: [d.org]\n"), project)
	var problems Problems
	if !errors.As(err, &problems) || len(problems) != 1 {
		t.Fatal(err)
	}
	_, line, _ := strings.Cut(problems[0].Fix, ": \"")
	if line = strings.TrimSuffix(line, `"`); line != `network: [d.org, "*.a.org", b.org, c.org:8443]` {
		t.Errorf("fix: %s", line)
	}
	if _, err := Parse([]byte(head+"  "+line+"\n"), project); err != nil {
		t.Error(err)
	}
}

func FuzzPart(f *testing.F) {
	f.Add([]byte(checksPart), []byte("SCRIPT: test"))
	f.Fuzz(func(t *testing.T, part, with []byte) {
		start := time.Now()
		recipe := "version: 1\nimage: debian:13\nparts: {p: p.yml}\nsteps: [{use: p, with: {" + string(with) + "}}, {use: p, needs: []}]\n"
		r, err := Parse([]byte(recipe), files{"p.yml": string(part)})
		if took := time.Since(start); took > time.Second {
			t.Fatalf("reading took %v", took)
		}
		if (r == nil) == (err == nil) {
			t.Fatal("a recipe or an error is expected, never both")
		}
	})
}

// The check of a part and the network gate must agree. Otherwise a part could
// reach a site that the recipe does not show.
func TestCoveredSites(t *testing.T) {
	hosts := []string{"a.org", "b.a.org", "c.b.a.org", "xa.org", "org.a"}
	ports := []int{22, 80, 443, 8443}
	var sites []Site
	for _, host := range append([]string{"*.a.org", "*.b.a.org"}, hosts...) {
		for _, port := range append([]int{0}, ports...) {
			sites = append(sites, Site{Host: host, Port: port})
		}
	}
	for _, allowed := range sites {
		if !allowed.covers(allowed) {
			t.Errorf("%v does not cover itself", allowed)
		}
		for _, asked := range sites {
			for _, host := range hosts {
				for _, port := range ports {
					if allowed.covers(asked) && asked.Allows(host, port) && !allowed.Allows(host, port) {
						t.Errorf("%v covers %v, but the gate refuses %s:%d", allowed, asked, host, port)
					}
				}
			}
		}
	}
}

func TestPartWithSeveralImages(t *testing.T) {
	r, err := Parse([]byte("version: 1\nimage: [debian:12, debian:13]\nparts: {p: p.yml}\nsteps: [{use: p}]\n"), files{"p.yml": "version: 1\ninputs: {image: {default: a}}\nsteps: [{run: ls}]\n"})
	if err != nil || len(r.Versions) != 2 || r.Steps[0].Env["image"] != "a" {
		t.Errorf("%+v, %v", r, err)
	}
}

const oneCommit = "0123456789012345678901234567890123456789" // YAML could take it for a number.

func fromGit(git, commit, file string) string {
	return "version: 1\nimage: debian:13\nparts:\n  p: {git: " + git + ", commit: " + commit + ", file: " + file + "}\nsteps: [{name: A, use: p}, {run: ls, needs: [A]}]\n"
}

func TestPartFromGit(t *testing.T) {
	text := fromGit("https://example.com/a/b", oneCommit, "ci/p.yml")
	origin := Origin{Repository: "https://example.com/a/b", Commit: oneCommit, File: "ci/p.yml"}

	_, err := Parse([]byte(text), files{})
	var missing *Missing
	if !errors.As(err, &missing) || len(missing.Parts) != 1 || missing.Parts[0] != origin || missing.Problems[0].Code != "missing-download" {
		t.Errorf("before the download: %v", err)
	}
	var problems Problems
	if !errors.As(err, &problems) || len(problems) != 1 {
		t.Errorf("other callers see no problem: %v", err)
	}
	// With another mistake, nothing may be downloaded.
	if _, err := Parse([]byte(text+"other: x\n"), files{}); errors.As(err, &missing) || !errors.As(err, &problems) || len(problems) != 2 {
		t.Errorf("with a mistake: %v", err)
	}

	r, err := Parse([]byte(text), files{origin.String(): "version: 1\nsteps: [{run: ls}]\n"})
	if err != nil || len(r.Steps) != 2 || r.Steps[0].Part != origin.String() {
		t.Errorf("%+v, %v", r, err)
	}
	// It gets no more rights than a file of the project.
	_, err = Parse([]byte(text), files{origin.String(): "version: 1\nsteps: [{run: ls, network: [c.org]}]\n"})
	if !errors.As(err, &problems) || problems[0].Code != "missing-site" {
		t.Errorf("an unapproved site: %v", err)
	}
	_, err = Parse([]byte(text), files{origin.String(): "version: 1\nsteps: []\n"})
	if !errors.As(err, &problems) || problems[0].File != "example.com/a/b@012345678901:ci/p.yml" {
		t.Errorf("a mistake in the part: %v", err)
	}
}

func TestWrongOrigins(t *testing.T) {
	const good = "https://example.com/a/b"
	for name, test := range map[string]struct{ code, text string }{
		"other protocol": {"wrong-part", fromGit("http://example.com/a/b", oneCommit, "p.yml")},
		"ssh":            {"wrong-part", fromGit("git@example.com:a/b", oneCommit, "p.yml")},
		"program":        {"wrong-part", fromGit("\"ext::sh -c id\"", oneCommit, "p.yml")},
		"file":           {"wrong-part", fromGit("file:///etc", oneCommit, "p.yml")},
		"option":         {"wrong-part", fromGit("--upload-pack=id", oneCommit, "p.yml")},
		"password":       {"wrong-part", fromGit("https://me:x@example.com/a", oneCommit, "p.yml")},
		"port":           {"wrong-part", fromGit("https://example.com:22/a", oneCommit, "p.yml")},
		"address":        {"wrong-part", fromGit("https://127.0.0.1/a", oneCommit, "p.yml")},
		"short address":  {"wrong-part", fromGit("https://localhost/a", oneCommit, "p.yml")},
		"pattern":        {"wrong-part", fromGit("https://*.example.com/a", oneCommit, "p.yml")},
		"large letters":  {"wrong-part", fromGit("https://Example.com/a", oneCommit, "p.yml")},
		"question":       {"wrong-part", fromGit("\"https://example.com/a?b\"", oneCommit, "p.yml")},
		"up":             {"wrong-part", fromGit("https://example.com/a/../b", oneCommit, "p.yml")},
		"no path":        {"wrong-part", fromGit("https://example.com", oneCommit, "p.yml")},
		"two lines":      {"wrong-part", fromGit("\"https://example.com/a\\nb\"", oneCommit, "p.yml")},
		"long":           {"wrong-part", fromGit("https://example.com/"+strings.Repeat("a", 300), oneCommit, "p.yml")},
		"branch":         {"wrong-commit", fromGit(good, "main", "p.yml")},
		"short commit":   {"wrong-commit", fromGit(good, oneCommit[:12], "p.yml")},
		"list":           {"wrong-commit", fromGit(good, "["+oneCommit+"]", "p.yml")},
		"file outside":   {"wrong-part", fromGit(good, oneCommit, "../p.yml")},
		"other file":     {"wrong-part", fromGit(good, oneCommit, "p.sh")},
		"no commit":      {"wrong-part", strings.Replace(fromGit(good, oneCommit, "p.yml"), ", commit: "+oneCommit, "", 1)},
		"other key":      {"unknown-key", fromGit(good, oneCommit, "p.yml, tag: v1")},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []string
			_, err := Parse([]byte(test.text), asking{&asked})
			var problems Problems
			var missing *Missing
			if !errors.As(err, &problems) || len(problems) != 1 || problems[0].Code != test.code || errors.As(err, &missing) || len(asked) != 0 {
				t.Errorf("want one %s, got %v, asked for %v", test.code, err, asked)
			}
		})
	}
}

func TestShowParts(t *testing.T) {
	// The step does not use it correctly yet, and that is no problem here.
	parts, err := Parts([]byte("version: 1\nparts: {b: b.yml, a: ci/checks.yml}\nsteps: [{use: a}]\n"), files{
		"ci/checks.yml": checksPart, "b.yml": "version: 1\nsteps: [{run: ls, root: true}]\n",
	})
	if err != nil || len(parts) != 2 || parts[0].Name != "a" || !parts[1].Root || parts[0].Root {
		t.Fatalf("%+v, %v", parts, err)
	}
	a := parts[0]
	if len(a.Inputs) != 4 || !a.Inputs[0].Required || a.Inputs[0].About != "The npm script to run" || a.Inputs[1].Default != "2" || !slices.Equal(a.Network, []string{"registry.npmjs.org"}) {
		t.Errorf("%+v", a)
	}
	if parts, err := Parts([]byte("version: 1\nsteps: [{run: ls}]\n"), files{}); err != nil || len(parts) != 0 {
		t.Errorf("%v, %v", parts, err)
	}
}
