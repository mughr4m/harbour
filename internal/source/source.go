// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package source takes a fixed copy of a project, with its uncommitted changes.
// It reads the project as data and never starts a program that the project
// configures.
package source

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxFiles = 200_000
	maxBytes = 2 << 30
	maxNames = 20_000 // For a first look at a folder without Git.
	maxDepth = 5
)

var foreign = []string{"node_modules", "venv", "env", "__pycache__", "site-packages", "Library"}

// Copy describes a copy that was written.
type Copy struct {
	Files    int      `json:"files"`
	Bytes    int64    `json:"bytes"`
	Checksum string   `json:"checksum"`
	Commit   string   `json:"commit,omitempty"`
	Branch   string   `json:"branch,omitempty"`
	Tag      string   `json:"tag,omitempty"`    // The one that was chosen.
	Staged   bool     `json:"staged,omitempty"` // Only the staged changes were copied.
	Secrets  []string `json:"left_out_secrets,omitempty"`
	Folders  []string `json:"left_out_folders,omitempty"`
	Alike    []string `json:"same_except_case,omitempty"` // Names that this computer may store as one file.
	Sparse   int      `json:"not_checked_out,omitempty"`  // Files that a sparse checkout leaves out.

	// These describe the Git history, if it was copied.
	Commits    int      `json:"history_commits,omitempty"`
	OldSecrets []string `json:"history_secrets,omitempty"` // Files in the history that look like secrets.
}

// FindRoot walks up from a folder to the first one that contains a file.
func FindRoot(start, file string) (string, error) {
	folder, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		info, err := os.Lstat(filepath.Join(folder, file))
		if err == nil && info.Mode().IsRegular() {
			return folder, nil
		}
		parent := filepath.Dir(folder)
		if parent == folder {
			return "", fmt.Errorf("no %s in this folder or above it. To draft one: harbour init (%w)", file, fs.ErrNotExist)
		}
		folder = parent
	}
}

// Names lists the files of a project without reading them, for a look at a folder
// that may be no project at all. Without Git, it stays near the root and leaves
// out folders in which tools keep the code of others.
func Names(ctx context.Context, folder string) ([]string, error) {
	if hasGit(folder) {
		names, _, _, err := list(ctx, folder)
		return names, err
	}
	var names []string
	err := filepath.WalkDir(folder, func(full string, entry fs.DirEntry, err error) error {
		if full == folder {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name, _ := filepath.Rel(folder, full)
		name = filepath.ToSlash(name)
		if entry.IsDir() {
			hidden := strings.HasPrefix(entry.Name(), ".") && name != ".github"
			if err != nil || hidden || strings.Count(name, "/") >= maxDepth || slices.Contains(foreign, entry.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if len(names) >= maxNames {
			return fs.SkipAll
		}
		names = append(names, name)
		return nil
	})
	slices.Sort(names)
	return names, err
}

// Write copies the project into a tar stream. Files that Git ignores and files
// that look like secrets are left out. The Git history is added on request.
func Write(ctx context.Context, folder string, out io.Writer, history bool) (*Copy, error) {
	names, sparse, inGit, err := list(ctx, folder)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	result := &Copy{Sparse: sparse}
	if inGit {
		result.Commit = git1(ctx, folder, "rev-parse", "--verify", "--quiet", "HEAD")
		result.Branch = git1(ctx, folder, "symbolic-ref", "--quiet", "--short", "HEAD")
	}
	buffered := bufio.NewWriterSize(out, copyFrom)
	archive := tar.NewWriter(buffered)
	sum := sha256.New()
	var wanted, copied []string
	for _, name := range names {
		if looksSecret(name) {
			result.Secrets = append(result.Secrets, name)
		} else {
			wanted = append(wanted, name)
		}
	}
	err = inOrder(ctx, root, wanted, func(file *found, content []byte) error {
		if file.gone {
			return nil
		}
		var err error
		switch file.kind {
		case 0:
			err = result.file(root, file, content, archive, sum)
			copied = append(copied, file.name)
		case fs.ModeSymlink:
			result.Files++
			err = addLink(file.name, file.target, archive, sum)
		case fs.ModeDir:
			result.Folders = append(result.Folders, file.name)
		default:
			err = fmt.Errorf("%s is neither a file, a folder nor a link", file.name)
		}
		if err == nil && (result.Files > maxFiles || result.Bytes > maxBytes) {
			err = tooLarge()
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	result.Alike = alike(copied)
	if history {
		if err := result.history(ctx, folder, archive, false); err != nil {
			return nil, err
		}
	}
	result.Checksum = "sha256:" + hex.EncodeToString(sum.Sum(nil))
	return result, errors.Join(archive.Close(), buffered.Flush())
}

// file adds a file. The content of a large one is read now.
func (c *Copy) file(root *os.Root, file *found, content []byte, archive *tar.Writer, sum io.Writer) error {
	header := file.header
	c.Files++
	c.Bytes += header.Size
	if file.small {
		return addContent(header, content, file.sum, archive, sum)
	}
	open, err := root.Open(file.name)
	if err != nil {
		return err
	}
	defer open.Close()
	if header, err = describe(open, file.name); err != nil {
		return err
	}
	c.Bytes += header.Size - file.header.Size
	if err := addFile(header, open, archive, sum); err != nil {
		return fmt.Errorf("%s changed while it was read: %w", file.name, err)
	}
	return nil
}

// list names the files to copy, relative to the folder, with forward slashes. It
// counts the files that a sparse checkout leaves out.
func list(ctx context.Context, folder string) (names []string, sparse int, inGit bool, err error) {
	if hasGit(folder) {
		out, err := git(ctx, folder, "ls-files", "-z", "-t", "--cached", "--others", "--exclude-standard")
		if err != nil {
			return nil, 0, true, fmt.Errorf("git cannot list the files of the project: %w", err)
		}
		for line := range strings.SplitSeq(string(out), "\x00") {
			state, name, _ := strings.Cut(line, " ")
			if name == "" {
				continue
			}
			names = append(names, strings.TrimSuffix(name, "/"))
			if state == "S" {
				if _, err := os.Lstat(filepath.Join(folder, name)); err != nil {
					sparse++
				}
			}
		}
		slices.Sort(names)
		return slices.Compact(names), sparse, true, nil // A file in a merge conflict is listed several times.
	}
	err = filepath.WalkDir(folder, func(full string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		name, err := filepath.Rel(folder, full)
		if err != nil {
			return err
		}
		if len(names) >= maxFiles {
			return fmt.Errorf("the project has more than %d files", maxFiles)
		}
		names = append(names, filepath.ToSlash(name))
		return nil
	})
	slices.Sort(names)
	return names, 0, false, err
}

func hasGit(folder string) bool {
	for {
		if _, err := os.Lstat(filepath.Join(folder, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(folder)
		if parent == folder {
			return false
		}
		folder = parent
	}
}

// git runs one of the few read-only commands that Harbour needs. The options
// turn off the settings with which a repository can start a program. Commands
// that compare file contents, such as "git status", are not used, because they
// can start filters.
func git(ctx context.Context, folder string, args ...string) ([]byte, error) {
	return output(gitCommand(ctx, folder, args...))
}

func gitCommand(ctx context.Context, folder string, args ...string) *exec.Cmd {
	safe := []string{"--no-pager", "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-C", folder}
	command := exec.CommandContext(ctx, "git", append(safe, args...)...)
	command.Env = gitEnv()
	return command
}

func gitEnv() []string {
	var env []string
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "GIT_") {
			env = append(env, variable)
		}
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1")
}

func output(command *exec.Cmd) ([]byte, error) {
	var stderr bytes.Buffer
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil && stderr.Len() > 0 {
		return nil, errors.New(strings.TrimSpace(stderr.String()))
	}
	return out, err
}

// git1 returns one line, or nothing if the repository has no answer, for
// example before its first commit.
func git1(ctx context.Context, folder string, args ...string) string {
	out, err := git(ctx, folder, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

var (
	secretNames    = []string{".env", ".envrc", ".netrc", ".pypirc", ".pgpass", ".git-credentials", "credentials.json", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519"}
	secretEndings  = []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx", ".mobileprovision"}
	exampleEndings = []string{".example", ".sample", ".template", ".dist"}
)

// looksSecret judges a file by its name only. It protects against accidents and
// does not find every secret.
func looksSecret(name string) bool {
	base := strings.ToLower(path.Base(name))
	for _, ending := range exampleEndings {
		if strings.HasSuffix(base, ending) {
			return false
		}
	}
	if slices.Contains(secretNames, base) || strings.HasPrefix(base, ".env.") {
		return true
	}
	return slices.ContainsFunc(secretEndings, func(ending string) bool { return strings.HasSuffix(base, ending) })
}
