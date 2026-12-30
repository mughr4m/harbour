// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package draft

import (
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mughr4m/harbour/internal/recipe"
)

var update = flag.Bool("update", false, "write the drafts of the example projects again")

// files lists a folder in the order that Harbour uses.
func files(t *testing.T, folder string) (names []string) {
	t.Helper()
	if err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(folder, path)
		names = append(names, filepath.ToSlash(name))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	return names
}

func folderWith(t *testing.T, content map[string]string) string {
	t.Helper()
	folder := t.TempDir()
	for name, text := range content {
		full := filepath.Join(folder, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return folder
}

// Each example project has the recipe that Harbour drafts for it. The tests in
// internal/run start these recipes in real machines.
func TestExamples(t *testing.T) {
	examples, err := filepath.Glob("testdata/*")
	if err != nil || len(examples) == 0 {
		t.Fatalf("no examples: %v", err)
	}
	for _, folder := range examples {
		t.Run(filepath.Base(folder), func(t *testing.T) {
			made, err := Make(folder, files(t, folder))
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(folder, recipe.FileName)
			if *update {
				if err := os.WriteFile(file, made.Text, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(file)
			if err != nil || string(want) != string(made.Text) {
				t.Errorf("%v\ngot:\n%s\nwant:\n%s", err, made.Text, want)
			}
			if made.Starter {
				return
			}
			// Every step says which file caused it.
			for _, line := range strings.Split(string(made.Text), "\n") {
				if name, found := strings.CutPrefix(line, "  - name: "); found && !strings.Contains(name, " # From ") {
					t.Errorf("a step does not name its file: %s", line)
				}
			}
		})
	}
}

func TestRules(t *testing.T) {
	all, err := rules()
	if err != nil {
		t.Fatal(err)
	}
	conditions := func(r rule) (found []condition) {
		for _, v := range r.Versions {
			found = append(found, v.condition)
		}
		for _, g := range r.Steps {
			for _, c := range g.Choices {
				found = append(found, c.When...)
			}
		}
		return found
	}
	for _, r := range all {
		for _, c := range conditions(r) {
			if _, err := regexp.Compile(c.Match); err != nil || len(c.File) == 0 {
				t.Errorf("%s: %+v: %v", r.Name, c, err)
			}
		}
		if r.Tool != "" && (r.Default == "" || len(r.Files) == 0 || len(r.Steps) == 0) {
			t.Errorf("%s is not complete", r.Name)
		}
	}
}

func TestMake(t *testing.T) {
	const script = `{"scripts": {"test": "jest"}}`
	for name, test := range map[string]struct {
		files map[string]string
		has   []string
		not   []string
	}{
		"a toolchain":             {map[string]string{"go.mod": "module a\n\ngo 1.25\n\ntoolchain go1.26.2\n"}, []string{`go: "1.26.2" # From go.mod`, "The project has no Go tests."}, []string{"go mod download", "go test"}},
		"Go modules inside":       {map[string]string{"go.mod": "go 1.27\n", "go.sum": "", "vendor/modules.txt": ""}, []string{"go vet ./..."}, []string{"network", "needs"}},
		"CRLF":                    {map[string]string{"go.mod": "module a\r\n\r\ngo 1.26\r\n"}, []string{`go: "1.26"`}, nil},
		"a range":                 {map[string]string{"package.json": `{"engines": {"node": "^20 || >=22"}, "scripts": {"test": "jest"}}`}, []string{`node: "24" # The default of harbour init`, "No file names one version of Node.js"}, nil},
		"an old lower limit":      {map[string]string{"package.json": `{"engines": {"node": ">=18.2"}, "scripts": {"test": "jest"}}`}, []string{`node: "24" # From package.json`}, []string{"No file names"}},
		"a new lower limit":       {map[string]string{"package.json": `{"engines": {"node": ">= 26"}}`}, []string{`node: "26" # From package.json`}, nil},
		"an exact version":        {map[string]string{"package.json": script, ".nvmrc": "v22.11.0\n"}, []string{`node: "22.11.0" # From .nvmrc`}, nil},
		"a name for a version":    {map[string]string{"package.json": script, ".nvmrc": "lts/*\n"}, []string{`node: "24" # The default`}, nil},
		"no lockfile":             {map[string]string{"package.json": script}, []string{"npm install --no-audit", "no lockfile", "run: npm test\n"}, []string{"npm ci"}},
		"the example of npm":      {map[string]string{"package.json": `{"scripts": {"test": "echo \"Error: no test specified\" && exit 1"}}`}, []string{"only the example of npm"}, []string{"npm test"}},
		"an unknown manager":      {map[string]string{"package.json": script, "bun.lock": ""}, []string{"does not know", `The step "Test" is missing`, "Look around"}, []string{"{{", "npm"}},
		"a newer yarn":            {map[string]string{"package.json": script, "yarn.lock": "__metadata:\n  version: 8\n"}, []string{"does not know"}, []string{"yarn install"}},
		"pnpm without a version":  {map[string]string{"package.json": script, "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"}, []string{"pnpm@10\n", "--frozen-lockfile", "run: pnpm test\n"}, nil},
		"broken JSON":             {map[string]string{"package.json": "{"}, []string{`node: "24"`, `no script "test"`}, nil},
		"a script that is a list": {map[string]string{"package.json": `{"scripts": ["test"]}`}, []string{`no script "test"`}, nil},
		"Python without tests":    {map[string]string{"requirements.txt": "", "a.py": ""}, []string{"No Python tests were found"}, []string{"-m pytest"}},
		"only settings":           {map[string]string{"pyproject.toml": "[tool.ruff]\n", "test_a.py": ""}, []string{"pip install --quiet --disable-pip-version-check pytest\n", "python -m pytest"}, []string{"--editable"}},
		"both requirements":       {map[string]string{"requirements.txt": "", "requirements-dev.txt": "", "test_a.py": ""}, []string{"--requirement requirements.txt --requirement requirements-dev.txt"}, nil},
		"setup.py":                {map[string]string{"setup.py": "", "a_test.py": ""}, []string{"--editable . pytest", "setup.py has no lockfile"}, nil},
		"other extras":            {map[string]string{"pyproject.toml": "[project]\nname = 'a'\n[project.optional-dependencies]\ndocs = ['a']\n[tool.x]\ntest = 1\n", "test_a.py": ""}, []string{"--editable . pytest"}, []string{".[test]"}},
		"uv without pytest":       {map[string]string{"pyproject.toml": "", "uv.lock": "name = \"idna\"\n", "test_a.py": ""}, []string{"-m unittest discover"}, []string{"pytest"}},
		"an exact Python":         {map[string]string{"pyproject.toml": "[project]\nrequires-python = \"==3.11.*\"\n"}, []string{`python: "3.11" # From pyproject.toml`}, nil},
		"a new Python":            {map[string]string{"pyproject.toml": "[project]\nrequires-python = \">=3.14,<4\"\n"}, []string{`python: "3.14" # From pyproject.toml`}, nil},
		"nothing":                 {nil, []string{"image: docker.io/library/debian:13", "Look around"}, []string{"tools:"}},
		"others":                  {map[string]string{"Cargo.toml": "", "Makefile": "", ".github/workflows/a.yml": "", "compose.yaml": ""}, []string{"Rust has no rule yet", "Makefile: ", "another CI service", "database"}, nil},
		"packages below":          {map[string]string{"go.mod": "go 1.27\n", "web/package.json": script, "b/go.mod": ""}, []string{"web/package.json: Another", "b/go.mod: Another"}, []string{"node:", "# - go.mod"}},
	} {
		t.Run(name, func(t *testing.T) {
			folder := folderWith(t, test.files)
			made, err := Make(folder, files(t, folder))
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range test.has {
				if !strings.Contains(string(made.Text), text) {
					t.Errorf("the draft has no %q:\n%s", text, made.Text)
				}
			}
			for _, text := range test.not {
				if strings.Contains(string(made.Text), text) {
					t.Errorf("the draft has %q:\n%s", text, made.Text)
				}
			}
		})
	}
}

// A file of the project cannot add a command, a key or a line to the draft.
func TestHostileProject(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	folder := folderWith(t, map[string]string{
		"package.json":    `{"packageManager": "pnpm@1.2.3+$(touch owned)", "scripts": {"test": "x\"; touch owned #"}, "engines": {"node": "20\"\nimage: evil"}}`,
		"pnpm-lock.yaml":  "lockfileVersion: '9.0'\n",
		"pyproject.toml":  "[project]\nrequires-python = \"==3.13; touch owned\"\n[project.optional-dependencies]\n\"test]; touch owned\" = []\n",
		".python-version": "3.12\n",
		".tool-versions":  "python 3.13$(touch owned)\nnodejs 20;touch owned\n",
		"a\nsteps: [{run: touch owned}]\n#/go.mod":                "",
		"tests/x\n    run: touch owned\n#\u202e\x1b[2J/test_a.py": "",
	})
	if err := os.Symlink(outside, filepath.Join(folder, ".nvmrc")); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(folder, ".python-version"), maxFile+1); err != nil {
		t.Fatal(err)
	}
	made, err := Make(folder, files(t, folder))
	if err != nil {
		t.Fatal(err)
	}
	text := string(made.Text)
	read, err := recipe.Parse(made.Text, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range read.Steps {
		if strings.Contains(step.Run, "touch") {
			t.Errorf("a command came from the project: %s", step.Run)
		}
	}
	if strings.ContainsAny(text, "\x1b\u202e") || strings.Contains(text, "\nsteps: [") || strings.Contains(text, `node: "22"`) {
		t.Errorf("the draft has raw text of the project:\n%s", text)
	}
	if !strings.Contains(text, "larger than 8 MB") {
		t.Errorf("the large file is not mentioned:\n%s", text)
	}
	for _, found := range made.Found {
		if strings.ContainsAny(found.File, "\n\x1b\u202e") {
			t.Errorf("a name of a file is not safe to print: %q", found.File)
		}
	}
}
