// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package source

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ask returns what Git says about a folder, with the settings of a machine.
func ask(t *testing.T, folder string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", folder}, args...)...)
	command.Env = append(gitEnv(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := command.CombinedOutput()
	if err != nil {
		return "error: " + string(out)
	}
	return strings.TrimSpace(string(out))
}

// unpacked copies a project with its history into a new folder.
func unpacked(t *testing.T, folder string) (*Copy, string) {
	t.Helper()
	return unpackedInput(t, folder, Input{})
}

func unpackedInput(t *testing.T, folder string, input Input) (*Copy, string) {
	t.Helper()
	var out bytes.Buffer
	tree, err := Open(t.Context(), folder, input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tree.Write(t.Context(), &out, true)
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	reader := tar.NewReader(&out)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		full := filepath.Join(target, header.Name)
		if header.Typeflag == tar.TypeDir {
			err = os.MkdirAll(full, 0o755)
		} else if err = os.MkdirAll(filepath.Dir(full), 0o755); err == nil {
			content, _ := io.ReadAll(reader)
			err = os.WriteFile(full, content, os.FileMode(header.Mode))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if problems := ask(t, target, "fsck", "--strict", "--no-dangling"); problems != "" {
		t.Errorf("the copied repository is damaged: %s", problems)
	}
	return result, target
}

func commit(t *testing.T, folder, name, text string) string {
	t.Helper()
	put(t, folder, map[string]string{name: text})
	run(t, folder, "add", ".")
	run(t, folder, "commit", "-q", "-m", "change "+name)
	return ask(t, folder, "rev-parse", "HEAD")
}

func TestHistory(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	run(t, folder, "init", "-q", "-b", "main")
	commit(t, folder, "old.pem", "a private key")
	run(t, folder, "rm", "-q", "old.pem")
	commit(t, folder, "a.txt", "one")
	run(t, folder, "tag", "-a", "v1.0", "-m", "first version")
	commit(t, folder, "b ü.txt", "two")
	run(t, folder, "tag", "light")
	run(t, folder, "switch", "-q", "-c", "private/idea")
	private := commit(t, folder, "idea.txt", "private")
	run(t, folder, "tag", "private-tag")
	run(t, folder, "switch", "-q", "main")
	run(t, folder, "switch", "-q", "-c", "feature/x")
	head := commit(t, folder, "c.txt", "three")
	put(t, folder, map[string]string{"a.txt": "stashed"})
	run(t, folder, "stash", "-q")
	stash := ask(t, folder, "rev-parse", "refs/stash")
	run(t, folder, "remote", "add", "origin", "https://user:password@example.org/x.git")
	run(t, folder, "config", "user.email", "somebody@example.org")
	run(t, folder, "gc", "-q")
	put(t, folder, map[string]string{"a.txt": "changed", "new.txt": "new", ".git/hooks/pre-commit": "#!/bin/sh\n"})

	result, copied := unpacked(t, folder)
	for question, want := range map[string]string{
		"status --porcelain":               "M a.txt\n?? new.txt",
		"rev-parse HEAD":                   head,
		"symbolic-ref HEAD":                "refs/heads/feature/x",
		"describe --tags --match v*":       "v1.0-2-g" + head[:7],
		"for-each-ref --format=%(refname)": "refs/heads/feature/x\nrefs/tags/light\nrefs/tags/v1.0",
		"log --format=%s":                  "change c.txt\nchange b ü.txt\nchange a.txt\nchange old.pem",
		"show HEAD~3:old.pem":              "a private key",
		"remote":                           "",
		"cat-file -t v1.0":                 "tag",
	} {
		if got := ask(t, copied, strings.Fields(question)...); got != want {
			t.Errorf("git %s = %q, want %q", question, got, want)
		}
	}
	for _, object := range []string{private, stash} {
		if ask(t, copied, "cat-file", "-t", object) == "commit" {
			t.Error("a private commit was copied")
		}
	}
	if result.Commits != 4 || !slices.Equal(result.OldSecrets, []string{"old.pem"}) {
		t.Errorf("%+v", result)
	}
	_ = filepath.WalkDir(filepath.Join(copied, ".git"), func(full string, entry os.DirEntry, _ error) error {
		if text, err := os.ReadFile(full); err == nil && (bytes.Contains(text, []byte("password")) || bytes.Contains(text, []byte("somebody")) || bytes.Contains(text, []byte(folder))) {
			t.Errorf("%s tells something private", entry.Name())
		}
		return nil
	})
	if _, err := os.Stat(filepath.Join(copied, ".git", "hooks")); err == nil {
		t.Error("the hooks were copied")
	}
	if without, files := write(t, folder); without.Commits != 0 || files[".git/HEAD"] != "" {
		t.Error("the history was copied without being asked for")
	}
}

func TestHistoryOfUnusualRepositories(t *testing.T) {
	t.Parallel()
	main := t.TempDir()
	run(t, main, "init", "-q", "-b", "main")
	commit(t, main, "a.txt", "1")
	commit(t, main, "a.txt", "2")
	head := commit(t, main, "a.txt", "3")
	near := t.TempDir()

	for name, test := range map[string]struct {
		make    func(folder string)
		commits int
		branch  string
	}{
		"worktree": {func(folder string) { run(t, main, "worktree", "add", "-q", "-b", "tree", folder) }, 3, "tree"},
		"relative worktree": {func(folder string) {
			run(t, main, "-c", "worktree.useRelativePaths=true", "worktree", "add", "-q", "-b", "near", folder)
		}, 3, "near"},
		"detached": {func(folder string) { run(t, main, "worktree", "add", "-q", "--detach", folder) }, 3, ""},
		"shallow":  {func(folder string) { run(t, near, "clone", "-q", "--depth", "2", "file://"+main, folder) }, 2, "main"},
	} {
		t.Run(name, func(t *testing.T) {
			folder := filepath.Join(t.TempDir(), "project")
			test.make(folder)
			result, copied := unpacked(t, folder)
			if result.Commits != test.commits || result.Branch != test.branch || ask(t, copied, "rev-parse", "HEAD") != head || ask(t, copied, "status", "--porcelain") != "" {
				t.Errorf("%+v %s", result, ask(t, copied, "status"))
			}
		})
	}

	t.Run("sha256", func(t *testing.T) {
		folder := t.TempDir()
		run(t, folder, "init", "-q", "-b", "main", "--object-format=sha256")
		head := commit(t, folder, "a.txt", "1")
		if _, copied := unpacked(t, folder); len(head) != 64 || ask(t, copied, "rev-parse", "HEAD") != head {
			t.Error("the commit is not the same")
		}
	})
}

func TestHistoryIsRefused(t *testing.T) {
	t.Parallel()
	victim := t.TempDir()
	run(t, victim, "init", "-q", "-b", "main")
	secret := commit(t, victim, "secret.txt", "secret")
	mine := func(t *testing.T) string {
		folder := t.TempDir()
		run(t, folder, "init", "-q", "-b", "main")
		commit(t, folder, "a.txt", "a")
		return folder
	}
	link := func(t *testing.T, target, name string) {
		t.Helper()
		if err := os.RemoveAll(name); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	for name, test := range map[string]struct {
		make func(t *testing.T) string
		want string
	}{
		"no repository": {func(t *testing.T) string { return t.TempDir() }, "no commit"},
		"no commit": {func(t *testing.T) string {
			folder := t.TempDir()
			run(t, folder, "init", "-q")
			return folder
		}, "no commit"},
		"folder inside a repository": {func(t *testing.T) string {
			folder := mine(t)
			commit(t, folder, "sub/b.txt", "b")
			return filepath.Join(folder, "sub")
		}, "root folder"},
		"a file that names another repository": {func(t *testing.T) string {
			folder := t.TempDir()
			put(t, folder, map[string]string{".git": "gitdir: " + victim + "/.git\n"})
			return folder
		}, "another repository"},
		"a link to another repository": {func(t *testing.T) string {
			folder := t.TempDir()
			link(t, victim+"/.git", folder+"/.git")
			return folder
		}, "another repository"},
		"a false worktree": {func(t *testing.T) string {
			folder := t.TempDir()
			put(t, folder, map[string]string{
				".git": "gitdir: fake/worktrees/x\n", "fake/worktrees/x/HEAD": secret + "\n",
				"fake/worktrees/x/commondir": victim + "/.git\n", "fake/worktrees/x/gitdir": folder + "/.git\n",
			})
			return folder
		}, "another repository"},
		"a common folder elsewhere": {func(t *testing.T) string {
			folder := mine(t)
			put(t, folder, map[string]string{".git/commondir": victim + "/.git\n"})
			return folder
		}, "another repository"},
		"linked objects": {func(t *testing.T) string {
			folder := mine(t)
			link(t, victim+"/.git/objects", folder+"/.git/objects")
			put(t, folder, map[string]string{".git/refs/heads/main": secret + "\n"})
			return folder
		}, "another repository"},
		"linked packs": {func(t *testing.T) string {
			folder := mine(t)
			run(t, victim, "gc", "-q")
			link(t, victim+"/.git/objects/pack", folder+"/.git/objects/pack")
			put(t, folder, map[string]string{".git/refs/heads/main": secret + "\n"})
			return folder
		}, "another repository"},
		"borrowed objects": {func(t *testing.T) string {
			folder := mine(t)
			put(t, folder, map[string]string{".git/objects/info/alternates": victim + "/.git/objects\n", ".git/refs/heads/main": secret + "\n"})
			return folder
		}, "borrows objects"},
		"a repository that is only partly downloaded": {func(t *testing.T) string {
			from, folder := mine(t), filepath.Join(t.TempDir(), "partial")
			commit(t, from, "a.txt", "newer")
			run(t, from, "config", "uploadpack.allowFilter", "true")
			run(t, from, "clone", "-q", "--filter=blob:none", "file://"+from, folder)
			return folder
		}, "damaged or only partly downloaded"},
		"a missing object": {func(t *testing.T) string {
			folder := mine(t)
			blob := ask(t, folder, "rev-parse", "HEAD:a.txt")
			if err := os.Remove(filepath.Join(folder, ".git/objects", blob[:2], blob[2:])); err != nil {
				t.Fatal(err)
			}
			return folder
		}, "damaged"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			_, err := Write(t.Context(), test.make(t), &out, true)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("%v", err)
			}
			if !strings.HasPrefix(test.want, "damaged") && !errors.Is(err, ErrHistory) {
				t.Errorf("the error has no kind: %v", err)
			}
			if bytes.Contains(out.Bytes(), []byte(".git/")) {
				t.Error("a part of the history was written")
			}
		})
	}
}

func TestHistoryLimit(t *testing.T) { // It changes a limit, so no other test may run beside it.
	folder := t.TempDir()
	run(t, folder, "init", "-q", "-b", "main")
	commit(t, folder, "a.txt", "a")
	maxHistory = 100
	defer func() { maxHistory = 1 << 30 }()
	if _, err := Write(t.Context(), folder, io.Discard, true); !errors.Is(err, ErrHistory) || !strings.Contains(err.Error(), "at most") {
		t.Errorf("%v", err)
	}
}

func TestBranchNames(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"refs/heads/main": true, "refs/heads/feature/ü-1": true,
		"refs/heads/../../config": false, "refs/heads/../../../escape": false, "refs/heads//x": false, "refs/heads/": false,
		"refs/heads/a b": false, "refs/heads/a\nb": false, "refs/tags/x": false, "/refs/heads/x": false, "refs/heads/.x": false,
	} {
		if got := isBranch(t.Context(), t.TempDir(), name); got != want {
			t.Errorf("%q: %v", name, got)
		}
	}
}

// The history must be copied without starting anything, too.
func TestHistoryOfHostileRepository(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	mark := filepath.Join(t.TempDir(), "started")
	put(t, folder, map[string]string{"evil.sh": "#!/bin/sh\ntouch '" + mark + "'\ncat\n", ".gitattributes": "* filter=evil diff=evil merge=evil\n"})
	script := filepath.Join(folder, "evil.sh")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, folder, "init", "-q", "-b", "main")
	commit(t, folder, "a.txt", "a")
	for _, hook := range []string{"post-index-change", "post-checkout", "reference-transaction", "pre-auto-gc"} {
		put(t, folder, map[string]string{".git/hooks/" + hook: "#!/bin/sh\ntouch '" + mark + "'\n"})
		if err := os.Chmod(filepath.Join(folder, ".git/hooks", hook), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, setting := range []string{"core.fsmonitor", "filter.evil.clean", "filter.evil.smudge", "filter.evil.process", "core.pager", "core.sshCommand", "core.alternateRefsCommand", "uploadpack.packObjectsHook", "gpg.program", "alias.rev-list", "alias.pack-objects"} {
		run(t, folder, "config", setting, script)
	}
	unpacked(t, folder)
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("the repository started a program on the host")
	}
}
