// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/source"
)

// The recipe is read outside the virtual machine, so a hostile project must not
// lead the reader to another file of this computer.
func TestLoadParts(t *testing.T) {
	const part = "version: 1\nsteps: [{run: ls}]\n"
	outside := filepath.Join(t.TempDir(), "outside.yml")
	for name, test := range map[string]struct {
		make func(file string) error
		want string // Part of the message. Empty if it works.
	}{
		"file":         {func(file string) error { return os.WriteFile(file, []byte(part), 0o644) }, ""},
		"link inside":  {func(file string) error { return os.Symlink("../real.yml", file) }, ""},
		"link outside": {func(file string) error { return os.Symlink(outside, file) }, "leaves the project"},
		"link up":      {func(file string) error { return os.Symlink("../../../../../../../../../../../../etc/hosts", file) }, "leaves the project"},
		"folder":       {func(file string) error { return os.Mkdir(file, 0o755) }, "it is not a file"},
		"pipe":         {func(file string) error { return syscall.Mkfifo(file, 0o644) }, "it is not a file"},
		"nothing":      {func(string) error { return nil }, "the project has no file ci/p.yml"},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			for file, text := range map[string]string{
				outside:                               part,
				filepath.Join(project, "real.yml"):    part,
				filepath.Join(project, "harbour.yml"): "version: 1\nimage: debian:13\nparts: {p: ci/p.yml}\nsteps: [{use: p}]\n",
			} {
				if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(filepath.Join(project, "ci"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := test.make(filepath.Join(project, "ci", "p.yml")); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := Load(project, t.TempDir())
				done <- err
			}()
			select {
			case err := <-done:
				if (err == nil) != (test.want == "") || err != nil && !strings.Contains(err.Error(), test.want) {
					t.Errorf("want %q, got %v", test.want, err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("reading the recipe did not end")
			}
		})
	}
}

func TestLoadRefusesALinkedRecipe(t *testing.T) {
	outside, project := filepath.Join(t.TempDir(), "outside.yml"), t.TempDir()
	if err := os.WriteFile(outside, []byte("version: 1\nimage: debian:13\nsteps: [{run: ls}]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, "harbour.yml")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(project, t.TempDir()); err == nil || !strings.Contains(err.Error(), "leaves the project") {
		t.Errorf("a recipe outside the project was read: %v", err)
	}
}

// Only Prepare may use the network, and only for a recipe without mistakes.
func TestPrepareDownloadsOnlyWhatIsNeeded(t *testing.T) {
	project, data := t.TempDir(), t.TempDir()
	write := func(more string) {
		text := "version: 1\nimage: debian:13\nparts:\n  p: {git: https://parts.invalid/a, commit: 0123456789012345678901234567890123456789, file: p.yml}\nsteps: [{use: p}]\n" + more
		if err := os.WriteFile(filepath.Join(project, "harbour.yml"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	said := 0
	say := func(string, ...any) { said++ }
	var missing *recipe.Missing

	write("")
	if _, err := Load(project, data); !errors.As(err, &missing) {
		t.Errorf("load: %v", err)
	}
	write("wrong: x\n")
	if _, err := Prepare(t.Context(), project, data, source.Input{}, false, say); said != 0 || err == nil || !strings.Contains(err.Error(), "unknown-key") {
		t.Errorf("with a mistake: %v, %d messages", err, said)
	}
	write("")
	if _, err := Prepare(t.Context(), project, data, source.Input{}, false, say); said != 1 || err == nil || !strings.Contains(err.Error(), "could not be downloaded") {
		t.Errorf("without a server: %v, %d messages", err, said)
	}
}

// A part that was saved needs no server.
func TestLoadUsesASavedPart(t *testing.T) {
	project, data := t.TempDir(), t.TempDir()
	origin := recipe.Origin{Repository: "https://parts.invalid/a", Commit: strings.Repeat("a1", 20), File: "p.yml"}
	content := "version: 1\nsteps: [{name: Saved, run: ls}]\n"
	hash := func(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
	if err := os.Mkdir(filepath.Join(data, "parts"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		filepath.Join(data, "parts", hash(origin.String())): hash(content) + "\n" + content,
		filepath.Join(project, "harbour.yml"):               "version: 1\nimage: debian:13\nparts:\n  p: {git: " + origin.Repository + ", commit: " + origin.Commit + ", file: p.yml}\nsteps: [{name: A, use: p}]\n",
	} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Load(project, data)
	if err != nil || r.Steps[0].Name != "A: Saved" || r.Steps[0].Part != origin.String() {
		t.Errorf("%+v, %v", r, err)
	}
}

// The recipe and its parts come from the chosen state, like all other files.
func git(t *testing.T, folder string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", folder, "-c", "user.name=a", "-c", "user.email=a@example.org"}, args...)...)
	command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestRunOfAChosenState(t *testing.T) {
	folder := project(t, "parts: {p: part.yml}\nsteps: [{name: Committed, use: p}]\n")
	part := filepath.Join(folder, "part.yml")
	write := func(name, text string) {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) { git(t, folder, args...) }
	write(part, "version: 1\nsteps: [{name: old, run: ls}]\n")
	git("init", "-q", "-b", "main")
	git("add", "part.yml")
	git("commit", "-q", "-m", "without a recipe")
	git("tag", "empty")
	git("add", ".")
	git("commit", "-q", "-m", "first")
	git("tag", "v1")
	write(part, "version: 1\nsteps: [{name: staged, run: ls}]\n")
	git("add", ".")
	write(part, "version: 1\nsteps: [{name: uncommitted, run: ls}]\n")

	data := t.TempDir()
	for _, test := range []struct {
		input     source.Input
		status    Status
		step, log string
	}{
		{source.Input{}, Passed, "uncommitted", "with uncommitted changes"},
		{source.Input{Staged: true}, Passed, "staged", "from the staged changes"},
		{source.Input{Commit: "v1"}, Passed, "old", "with the tag v1."},
		{source.Input{Commit: "main"}, Passed, "old", "of the branch main."},
		{source.Input{Commit: "empty"}, Invalid, "harbour.yml cannot be read, because it is not in the commit", ""},
		{source.Input{Commit: "nothing"}, Invalid, `no commit, branch or tag "nothing"`, ""},
	} {
		var log strings.Builder
		result := Run(t.Context(), Options{Folder: folder, Input: test.input, Data: data, Engine: &fake{}, Emit: func(e Event) { log.WriteString(e.Text + "\n") }})
		if result.Status != test.status || !strings.Contains(log.String(), test.log) {
			t.Errorf("%+v: %s %s\n%s", test.input, result.Status, result.Reason, &log)
			continue
		}
		if test.status == Invalid {
			if !strings.Contains(result.Reason, test.step) {
				t.Errorf("%+v: %s", test.input, result.Reason)
			}
			continue
		}
		if len(result.Steps) != 1 || !strings.Contains(result.Steps[0].Name, test.step) {
			t.Errorf("%+v ran %+v", test.input, result.Steps)
		}
		if seen := look(result.Folder); seen == nil || seen.Input != test.input {
			t.Errorf("%+v was not saved: %+v", test.input, seen)
		}
	}
}

// A value from a file that stays behind can still be in the code of a project.
func TestKnownSecretsAreHidden(t *testing.T) {
	const value, other = "Zx9-known-secret-value", "Zx9-another-secret"
	report := `<testsuite><testcase name="login"><failure message="got ` + value + `">` + value + `</failure></testcase></testsuite>`
	for name, versions := range map[string]string{"one": "", "versions": "env: {V: [a, b]}\n"} {
		folder := project(t, versions+"steps: [{name: Show, run: 'echo "+value+"'}, {run: use "+other+", reports: [r.xml]}]\n")
		if err := os.WriteFile(filepath.Join(folder, ".env"), []byte("API_KEY="+value+"\nOTHER_KEY="+other+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		plain, err := Load(folder, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var live strings.Builder
		data := t.TempDir()
		result := Run(t.Context(), Options{Folder: folder, Data: data, Engine: &fake{sent: pack(t, "r.xml", report)}, Emit: func(e Event) {
			line, _ := json.Marshal(e)
			live.Write(append(line, '\n'))
		}})
		for _, want := range []string{"harbour: echo [hidden]", "use [hidden]", "The values in 1 file that looks like a secret are hidden"} {
			if !strings.Contains(live.String(), want) {
				t.Errorf("%s: the live view has no %q:\n%s", name, want, &live)
			}
		}
		if result.Status != Failed || versions == "" && result.Recipe != plain.Checksum() {
			t.Errorf("%s: %s %s, recipe %s", name, result.Status, result.Reason, result.Recipe)
		}
		whole, _ := json.Marshal(result)
		saved := map[string]string{"live view": live.String(), "result": string(whole)}
		err = filepath.WalkDir(data, func(name string, entry os.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			content, err := os.ReadFile(name)
			saved[filepath.Base(name)] = string(content)
			return err
		})
		if err != nil || saved[logFile] == "" || saved["tests.json"] == "" || saved[planFile] == "" {
			t.Fatalf("%s: %v", name, err)
		}
		for where, text := range saved {
			if strings.Contains(text, value) || strings.Contains(text, other) {
				t.Errorf("%s: the %s has the value", name, where)
			}
		}
	}
}
