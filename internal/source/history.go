// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package source

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrHistory is the start of every reason why the history cannot be copied.
var ErrHistory = errors.New("the recipe asks for the Git history")

var maxHistory int64 = 1 << 30 // A variable for the tests.

// repository is what Harbour needs to know about the project's own repository.
type repository struct {
	objects string // The folder with all objects.
	shallow string // A file that names the commits whose parents are missing.
	format  string // The kind of checksum, sha1 or sha256.
	branch  string // Empty if no branch is checked out.
}

// history adds a new .git folder with the commit that is checked out, all
// commits before it and their tags. The folder is made from the objects alone.
// Settings, hooks, remote addresses, stashes and other branches stay behind. A
// chosen commit counts as checked out, on its own branch if it has one.
func (c *Copy) history(ctx context.Context, folder string, archive *tar.Writer, chosen bool) error {
	if c.Commit == "" {
		return fmt.Errorf("%w, and the project has no commit", ErrHistory)
	}
	from, err := findRepository(ctx, folder)
	if err != nil {
		return err
	}
	if chosen {
		if from.branch = ""; c.Branch != "" {
			from.branch = "refs/heads/" + c.Branch
		}
		if from.branch != "" && !isBranch(ctx, folder, from.branch) {
			return fmt.Errorf("%w, and %q is not a valid branch", ErrHistory, c.Branch)
		}
	}
	tags, err := git(ctx, folder, "for-each-ref", "--merged="+c.Commit, "--format=%(objectname) %(refname)", "refs/tags")
	if err != nil {
		return err
	}
	made, err := os.MkdirTemp("", "harbour-git-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(made)
	if err := c.newRepository(made, from, tags); err != nil {
		return err
	}
	start := []byte(c.Commit + "\n")
	for line := range bytes.Lines(tags) {
		object, _, _ := bytes.Cut(line, []byte(" "))
		start = append(append(start, object...), '\n')
	}
	if err := c.pack(ctx, made, from, start); errors.Is(err, ErrHistory) || ctx.Err() != nil {
		return err
	} else if err != nil {
		return fmt.Errorf("the Git history could not be read. It may be damaged or only partly downloaded: %w", err)
	}
	// The list of files is the one of the commit, so "git status" shows the
	// uncommitted changes.
	if _, err := inNew(ctx, made, nil, "read-tree", c.Commit); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(made, "objects", "info")); err != nil {
		return err
	}
	return addFolder(archive, made, ".git")
}

// findRepository makes sure that the history belongs to this project. A hostile
// project could name the repository of another project on this computer, whose
// history would then end up in the machine.
func findRepository(ctx context.Context, folder string) (*repository, error) {
	out, err := git(ctx, folder, "rev-parse", "--path-format=absolute", "--show-object-format", "--git-dir", "--git-common-dir", "--git-path", "objects", "--git-path", "shallow", "--show-prefix")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(out), "\n")
	if len(lines) < 6 {
		return nil, fmt.Errorf("%w, and Git gave an unexpected answer", ErrHistory)
	}
	if lines[5] != "" {
		return nil, fmt.Errorf("%w. This needs a recipe in the root folder of the repository", ErrHistory)
	}
	foreign := fmt.Errorf("%w, and the .git entry of the project leads to another repository", ErrHistory)
	own, err := isOwn(folder, lines[1], lines[2])
	if err != nil {
		return nil, err
	}
	if !own || filepath.Dir(lines[3]) != lines[2] {
		return nil, foreign
	}
	if real, err := withoutLinks(lines[3]); err != nil {
		return nil, err
	} else if !real {
		return nil, foreign
	}
	borrowed, err := os.ReadFile(filepath.Join(lines[3], "info", "alternates"))
	if err == nil && len(bytes.TrimSpace(borrowed)) > 0 {
		return nil, fmt.Errorf("%w, and the repository borrows objects from another one. \"git repack -a -d\" copies them, and then the file .git/objects/info/alternates can be removed", ErrHistory)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	branch := git1(ctx, folder, "symbolic-ref", "--quiet", "HEAD")
	if !strings.HasPrefix(branch, "refs/heads/") {
		branch = ""
	}
	if branch != "" && !isBranch(ctx, folder, branch) {
		return nil, fmt.Errorf("%w, and %q is not a valid branch", ErrHistory, branch)
	}
	return &repository{objects: lines[3], shallow: lines[4], format: lines[0], branch: branch}, nil
}

// isBranch checks a name that becomes a path. It comes from a file that can hold
// anything.
func isBranch(ctx context.Context, folder, name string) bool {
	_, err := git(ctx, folder, "check-ref-format", name)
	return err == nil && strings.HasPrefix(name, "refs/heads/") && filepath.IsLocal(name) && filepath.Clean(name) == name
}

// isOwn compares the project's .git entry with the folders that Git uses.
func isOwn(folder, gitDir, common string) (bool, error) {
	entry := filepath.Join(folder, ".git")
	info, err := os.Lstat(entry)
	if err != nil {
		return false, err
	}
	switch {
	case info.IsDir():
		return gitDir == common && same(entry, gitDir), nil
	case info.Mode().IsRegular():
		// A linked worktree. Its repository must know it, which a file in the
		// project cannot fake.
		if filepath.Dir(gitDir) != filepath.Join(common, "worktrees") {
			return false, nil
		}
		back, err := os.ReadFile(filepath.Join(gitDir, "gitdir"))
		if err != nil {
			return false, err
		}
		target := strings.TrimSpace(string(back))
		if !filepath.IsAbs(target) {
			target = filepath.Join(gitDir, target)
		}
		return same(entry, target), nil
	}
	return false, nil
}

func same(a, b string) bool {
	first, err1 := os.Lstat(a)
	second, err2 := os.Lstat(b)
	return err1 == nil && err2 == nil && os.SameFile(first, second)
}

func (c *Copy) newRepository(made string, from *repository, tags []byte) error {
	config := "[core]\n\trepositoryformatversion = 0\n\tfilemode = true\n\tbare = false\n"
	if from.format != "sha1" {
		config = strings.Replace(config, "version = 0", "version = 1", 1) + "[extensions]\n\tobjectformat = " + from.format + "\n"
	}
	files := map[string]string{
		"config":                  config,
		"HEAD":                    c.Commit + "\n",
		"objects/info/alternates": from.objects + "\n",
	}
	if from.branch != "" {
		files["HEAD"] = "ref: " + from.branch + "\n"
		files[from.branch] = c.Commit + "\n"
	}
	if len(tags) > 0 {
		files["packed-refs"] = string(tags)
	}
	for _, name := range []string{"objects/pack", "refs/heads", "refs/tags"} {
		if err := os.MkdirAll(filepath.Join(made, name), 0o700); err != nil {
			return err
		}
	}
	for name, text := range files {
		full := filepath.Join(made, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// pack writes all objects that the start needs into one file.
func (c *Copy) pack(ctx context.Context, made string, from *repository, start []byte) error {
	cut := map[string]bool{} // Whether a commit without its parents is part of the history.
	shallow, err := os.ReadFile(from.shallow)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(shallow) > 0 {
		for _, commit := range strings.Fields(string(shallow)) {
			cut[commit] = false
		}
		if err := os.WriteFile(filepath.Join(made, "shallow"), shallow, 0o600); err != nil {
			return err
		}
	}
	size, err := inNew(ctx, made, bytes.NewReader(start), "rev-list", "--objects", "--disk-usage", "--stdin")
	if err != nil {
		return err
	}
	if bytes, err := strconv.ParseInt(strings.TrimSpace(string(size)), 10, 64); err != nil {
		return err
	} else if bytes > maxHistory {
		return fmt.Errorf("%w, which has %d MB. Harbour copies at most %d MB", ErrHistory, bytes>>20, maxHistory>>20)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var problems bytes.Buffer
	list := newCommand(ctx, made, "rev-list", "--objects", "--stdin")
	list.Stdin, list.Stderr = bytes.NewReader(start), &problems
	objects, err := list.StdoutPipe()
	if err != nil {
		return err
	}
	pack := newCommand(ctx, made, "pack-objects", "-q", "--delta-base-offset", filepath.Join(made, "objects", "pack", "pack"))
	var packProblems bytes.Buffer
	pack.Stderr = &packProblems
	names, err := pack.StdinPipe()
	if err != nil {
		return err
	}
	if err := list.Start(); err != nil {
		return err
	}
	if err := pack.Start(); err != nil {
		cancel()
		_ = list.Wait()
		return err
	}
	readErr := c.readObjects(objects, names, cut)
	if readErr != nil {
		cancel()
	}
	names.Close()
	listErr, packErr := list.Wait(), pack.Wait()
	switch {
	case readErr != nil:
		return errors.Join(readErr, said(&packProblems))
	case listErr != nil:
		return errors.Join(listErr, said(&problems))
	case packErr != nil:
		return errors.Join(packErr, said(&packProblems))
	}
	return keepShallow(filepath.Join(made, "shallow"), cut)
}

func said(problems *bytes.Buffer) error {
	if text := strings.TrimSpace(problems.String()); text != "" {
		return errors.New(text)
	}
	return nil
}

// readObjects passes the list of objects on. It counts the commits, and looks
// for files that would be left out of the project.
func (c *Copy) readObjects(in io.Reader, out io.Writer, cut map[string]bool) error {
	secrets := map[string]bool{}
	reader, writer := bufio.NewReaderSize(in, 1<<16), bufio.NewWriterSize(out, 1<<16)
	for {
		line, err := reader.ReadString('\n')
		if errors.Is(err, io.EOF) && line == "" {
			break
		}
		if err != nil {
			return err
		}
		if _, err := writer.WriteString(line); err != nil {
			return err
		}
		object, name, named := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if !named {
			c.Commits++
			if _, ok := cut[object]; ok {
				cut[object] = true
			}
		} else if looksSecret(name) {
			secrets[name] = true
		}
	}
	for name := range secrets {
		c.OldSecrets = append(c.OldSecrets, name)
	}
	slices.Sort(c.OldSecrets)
	return writer.Flush()
}

func keepShallow(file string, cut map[string]bool) error {
	var used []string
	for commit, found := range cut {
		if found {
			used = append(used, commit+"\n")
		}
	}
	if len(used) == 0 {
		err := os.Remove(file)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	slices.Sort(used)
	return os.WriteFile(file, []byte(strings.Join(used, "")), 0o600)
}

// newCommand works in the repository that Harbour made. No setting of the
// project or of this computer applies there.
func newCommand(ctx context.Context, made string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "git", append([]string{"--no-pager"}, args...)...)
	command.Dir = made
	command.Env = append(gitEnv(), "GIT_DIR="+made, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	return command
}

func inNew(ctx context.Context, made string, in io.Reader, args ...string) ([]byte, error) {
	command := newCommand(ctx, made, args...)
	command.Stdin = in
	return output(command)
}

func addFolder(archive *tar.Writer, folder, name string) error {
	now := time.Now()
	return filepath.WalkDir(folder, func(full string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		below, err := filepath.Rel(folder, full)
		if err != nil {
			return err
		}
		header := &tar.Header{Name: filepath.ToSlash(filepath.Join(name, below)), Mode: 0o755, ModTime: now, Format: tar.FormatPAX}
		if entry.IsDir() {
			header.Typeflag = tar.TypeDir
			return archive.WriteHeader(header)
		}
		file, err := os.Open(full)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		header.Typeflag, header.Mode, header.Size = tar.TypeReg, 0o644, info.Size()
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		_, err = io.Copy(archive, file)
		return err
	})
}
