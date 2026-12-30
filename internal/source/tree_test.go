// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package source

import (
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// different is a project in which every state has other files.
func different(t *testing.T) (folder, first, second string) {
	t.Helper()
	folder = t.TempDir()
	run(t, folder, "init", "-q", "-b", "main")
	put(t, folder, map[string]string{"harbour.yml": "first", "a.txt": "first", ".gitignore": "ignored\n", ".env": "KEY=1", "run.sh": "x"})
	if err := os.Chmod(filepath.Join(folder, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(folder, "link")); err != nil {
		t.Fatal(err)
	}
	first = commit(t, folder, "sub/b.txt", "first")
	run(t, folder, "tag", "-a", "v1", "-m", "a tag with a text")
	run(t, folder, "branch", "old")
	second = commit(t, folder, "a.txt", "second")
	put(t, folder, map[string]string{"a.txt": "staged", "new.txt": "staged", "gone.txt": "staged"})
	run(t, folder, "add", ".")
	run(t, folder, "rm", "-q", "--cached", "sub/b.txt")
	put(t, folder, map[string]string{"a.txt": "uncommitted", "other.txt": "uncommitted", "ignored": "x"})
	if err := os.Remove(filepath.Join(folder, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	return folder, first, second
}

func TestChosenState(t *testing.T) {
	t.Parallel()
	folder, first, second := different(t)
	common := map[string]string{"harbour.yml": "first", ".gitignore": "ignored\n", "run.sh": "x (executable)", "link": "-> a.txt"}
	with := func(more map[string]string) map[string]string {
		all := maps.Clone(common)
		maps.Copy(all, more)
		return all
	}
	atFirst := with(map[string]string{"a.txt": "first", "sub/b.txt": "first"})
	atSecond := with(map[string]string{"a.txt": "second", "sub/b.txt": "first"})
	for _, test := range []struct {
		input               Input
		files               map[string]string
		commit, branch, tag string
	}{
		{Input{}, with(map[string]string{"a.txt": "uncommitted", "sub/b.txt": "first", "new.txt": "staged", "other.txt": "uncommitted"}), second, "main", ""},
		{Input{Staged: true}, with(map[string]string{"a.txt": "staged", "new.txt": "staged", "gone.txt": "staged"}), second, "main", ""},
		{Input{Commit: first}, atFirst, first, "", ""},
		{Input{Commit: first[:10]}, atFirst, first, "", ""},
		{Input{Commit: "HEAD"}, atSecond, second, "", ""},
		{Input{Commit: "HEAD~1"}, atFirst, first, "", ""},
		{Input{Commit: "main"}, atSecond, second, "main", ""},
		{Input{Commit: "old"}, atFirst, first, "old", ""},
		{Input{Commit: "refs/heads/old"}, atFirst, first, "old", ""},
		{Input{Commit: "v1"}, atFirst, first, "", "v1"},
		{Input{Commit: "refs/tags/v1"}, atFirst, first, "", "v1"},
	} {
		result, files := choose(t, folder, test.input)
		if !maps.Equal(files, test.files) {
			t.Errorf("%+v copied %v", test.input, files)
		}
		if result.Commit != test.commit || result.Branch != test.branch || result.Tag != test.tag || result.Staged != test.input.Staged {
			t.Errorf("%+v: %+v", test.input, result)
		}
		if !slices.Equal(result.Secrets, []string{".env"}) || result.Files != len(files) {
			t.Errorf("%+v: %+v", test.input, result)
		}
	}
}

// A clean folder, its staged state and its commit are the same project.
func TestChecksumIsTheSameForEveryInput(t *testing.T) {
	t.Parallel()
	folder, _, _ := different(t)
	run(t, folder, "add", ".")
	run(t, folder, "commit", "-q", "-m", "all")
	want, _ := write(t, folder)
	for _, input := range []Input{{Staged: true}, {Commit: "main"}} {
		if got, _ := choose(t, folder, input); got.Checksum != want.Checksum || got.Bytes != want.Bytes {
			t.Errorf("%+v: %+v, want %+v", input, got, want)
		}
	}
}

func TestChosenFilesAreFixed(t *testing.T) {
	t.Parallel()
	folder, _, _ := different(t)
	for _, input := range []Input{{Staged: true}, {Commit: "main"}} {
		tree, err := Open(t.Context(), folder, input)
		if err != nil {
			t.Fatal(err)
		}
		before, err := tree.Write(t.Context(), io.Discard, false)
		if err != nil {
			t.Fatal(err)
		}
		commit(t, folder, "a.txt", "later than "+before.Checksum)
		if after, err := tree.Write(t.Context(), io.Discard, false); err != nil || after.Checksum != before.Checksum {
			t.Errorf("%+v changed: %v", input, err)
		}
		if text, err := tree.Read(t.Context(), "./harbour.yml"); err != nil || string(text) != "first" {
			t.Errorf("%q %v", text, err)
		}
		for _, name := range []string{"missing", "link", "../harbour.yml", "sub"} {
			if _, err := tree.Read(t.Context(), name); err == nil {
				t.Errorf("%s was read", name)
			}
		}
	}
}

func TestChosenStateOfASubfolderAndWorktree(t *testing.T) {
	t.Parallel()
	folder, first, _ := different(t)
	if _, files := choose(t, filepath.Join(folder, "sub"), Input{Commit: "v1"}); !maps.Equal(files, map[string]string{"b.txt": "first"}) {
		t.Errorf("the subfolder has %v", files)
	}
	tree := filepath.Join(t.TempDir(), "tree")
	run(t, folder, "worktree", "add", "-q", "--detach", tree, first)
	put(t, tree, map[string]string{"a.txt": "in the worktree"})
	run(t, tree, "add", ".")
	if _, files := choose(t, tree, Input{Staged: true}); files["a.txt"] != "in the worktree" {
		t.Errorf("the worktree has %v", files)
	}
	if result, files := choose(t, tree, Input{Commit: "main"}); files["a.txt"] != "second" || result.Branch != "main" {
		t.Errorf("the worktree has %v", files)
	}
}

func TestHistoryOfAChosenCommit(t *testing.T) {
	t.Parallel()
	folder, first, second := different(t)
	for name, want := range map[string]struct{ commit, branch string }{"old": {first, "old"}, "v1": {first, ""}, "main": {second, "main"}} {
		result, target := unpackedInput(t, folder, Input{Commit: name})
		if got := ask(t, target, "rev-parse", "HEAD"); got != want.commit || result.Commit != want.commit {
			t.Errorf("%s: at %s", name, got)
		}
		if got := ask(t, target, "branch", "--show-current"); got != want.branch {
			t.Errorf("%s: on the branch %q", name, got)
		}
		if name != "main" && result.Commits != 1 {
			t.Errorf("%s: %d commits", name, result.Commits)
		}
	}
	if result, target := unpackedInput(t, folder, Input{Staged: true}); result.Commit != second || ask(t, target, "branch", "--show-current") != "main" {
		t.Errorf("%+v", result)
	}
}

func TestWrongChoice(t *testing.T) {
	t.Parallel()
	folder, first, _ := different(t)
	run(t, folder, "tag", "both")
	run(t, folder, "branch", "both")
	tree := ask(t, folder, "rev-parse", "HEAD^{tree}")
	for name, want := range map[string]string{
		"missing": "no commit, branch or tag", "--all": "no commit", "-h": "no commit", "a b": "no commit", "main\nold": "no commit",
		tree: "no commit", "HEAD:a.txt": "no commit", strings.Repeat("a", 40): "no commit", "main..old": "no commit", "^main": "no commit",
		"both": "a branch and a tag. Use refs/heads/both or refs/tags/both",
	} {
		if _, err := Open(t.Context(), folder, Input{Commit: name}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := Open(t.Context(), folder, Input{Commit: first, Staged: true}); !errors.Is(err, ErrInput) {
		t.Error(err)
	}
	if _, err := Open(t.Context(), t.TempDir(), Input{Staged: true}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "no Git repository") {
		t.Error(err)
	}

	// A project cannot name the repository of another one.
	thief := t.TempDir()
	put(t, thief, map[string]string{".git": "gitdir: " + filepath.Join(folder, ".git") + "\n"})
	linked := t.TempDir()
	if err := os.Symlink(filepath.Join(folder, ".git"), filepath.Join(linked, ".git")); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{thief, linked} {
		for _, input := range []Input{{Commit: "main"}, {Staged: true}} {
			if _, err := Open(t.Context(), other, input); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "another repository") {
				t.Errorf("%+v: %v", input, err)
			}
		}
	}
}

func TestConflictsAndMissingObjects(t *testing.T) {
	t.Parallel()
	folder, _, _ := different(t)
	object := ask(t, folder, "rev-parse", "HEAD:a.txt")
	run(t, folder, "add", ".")
	run(t, folder, "commit", "-q", "-m", "all")
	run(t, folder, "checkout", "-q", "old")
	commit(t, folder, "a.txt", "conflict")
	if ask(t, folder, "-c", "user.name=a", "-c", "user.email=a@example.org", "merge", "main"); !strings.Contains(ask(t, folder, "status"), "both modified") {
		t.Fatal("there is no conflict")
	}
	if _, err := Open(t.Context(), folder, Input{Staged: true}); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "merge conflict") {
		t.Error(err)
	}
	if err := os.Remove(filepath.Join(folder, ".git/objects", object[:2], object[2:])); err != nil {
		t.Fatal(err)
	}
	tree, err := Open(t.Context(), folder, Input{Commit: "main~1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tree.Write(t.Context(), io.Discard, false); !errors.Is(err, ErrInput) || !strings.Contains(err.Error(), "no content for a.txt") {
		t.Error(err)
	}
}

func TestUnusualEntries(t *testing.T) {
	t.Parallel()
	folder, first, _ := different(t)
	blob := func(text string) string {
		put(t, folder, map[string]string{"ignored": text})
		return ask(t, folder, "hash-object", "-w", "ignored")
	}
	run(t, folder, "update-index", "--add", "--cacheinfo", "160000,"+first+",module")
	run(t, folder, "update-index", "--add", "--cacheinfo", "100644,"+blob("B")+",A.TXT")
	result, files := choose(t, folder, Input{Staged: true})
	if !slices.Equal(result.Folders, []string{"module"}) || !slices.Equal(result.Alike, []string{"A.TXT", "a.txt"}) || files["A.TXT"] != "B" || files["a.txt"] != "staged" {
		t.Errorf("%+v %v", result, files)
	}
	for _, target := range []string{"/etc/hosts", "../secret"} {
		run(t, folder, "update-index", "--add", "--cacheinfo", "120000,"+blob(target)+",out")
		tree, err := Open(t.Context(), folder, Input{Staged: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tree.Write(t.Context(), io.Discard, false); err == nil || !strings.Contains(err.Error(), "outside the project") {
			t.Errorf("%s: %v", target, err)
		}
	}
	for _, name := range []string{"../a", "/a", "a/../../b", "./a", "a//b", ".git/config", "sub/.GIT/hooks/x", ""} {
		tree := &Tree{}
		if err := tree.list([]byte("100644 blob "+first+"\t"+name+"\x00"), false); !errors.Is(err, ErrInput) {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestSparseCheckout(t *testing.T) {
	t.Parallel()
	folder, _, _ := different(t)
	run(t, folder, "add", ".")
	run(t, folder, "commit", "-q", "-m", "all")
	put(t, folder, map[string]string{"left/c.txt": "c", "left/d.txt": "d"})
	run(t, folder, "add", ".")
	run(t, folder, "commit", "-q", "-m", "more")
	run(t, folder, "sparse-checkout", "set", "sub")
	result, files := write(t, folder)
	if result.Sparse != 2 || files["left/c.txt"] != "" || files["a.txt"] == "" {
		t.Errorf("%+v %v", result, files)
	}
	if result, files := choose(t, folder, Input{Commit: "main"}); result.Sparse != 0 || files["left/c.txt"] != "c" {
		t.Errorf("%+v %v", result, files)
	}
}
