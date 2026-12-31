// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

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
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Input chooses what is copied. Without a choice it is the project's folder with
// its uncommitted changes.
type Input struct {
	Staged bool   `json:"staged,omitempty"` // The files as "git commit" would save them.
	Commit string `json:"commit,omitempty"` // The name of a commit, branch or tag.
}

// ErrInput is the start of every reason why the chosen files cannot be tested.
var ErrInput = errors.New("the chosen version of the project cannot be tested")

const maxLink = 4 << 10 // The longest target of a link, in bytes.

// Tree is one fixed state of a project. For a commit and for staged changes, all
// files are known from the start. The project's folder is read by Write.
type Tree struct {
	folder string
	Input  Input
	Commit string // The full commit. Empty before the first one.
	Branch string
	Tag    string
	files  []entry
	made   time.Time
}

// entry is a file as Git has it.
type entry struct {
	name, mode, object string
}

// Open finds the chosen state of a project.
func Open(ctx context.Context, folder string, input Input) (*Tree, error) {
	t := &Tree{folder: folder, Input: input, made: time.Now()}
	if input == (Input{}) {
		return t, nil
	}
	if input.Staged && input.Commit != "" {
		return nil, fmt.Errorf("%w: it is either the staged changes or a commit", ErrInput)
	}
	if !hasGit(folder) {
		return nil, fmt.Errorf("%w: the project has no Git repository", ErrInput)
	}
	if err := ownObjects(ctx, folder); err != nil {
		return nil, err
	}
	if input.Staged {
		t.Commit = git1(ctx, folder, "rev-parse", "--verify", "--quiet", "HEAD")
		t.Branch = git1(ctx, folder, "symbolic-ref", "--quiet", "--short", "HEAD")
		out, err := git(ctx, folder, "ls-files", "-s", "-z")
		if err != nil {
			return nil, fmt.Errorf("git cannot list the staged files: %w", err)
		}
		return t, t.list(out, true)
	}
	if err := t.find(ctx, input.Commit); err != nil {
		return nil, err
	}
	out, err := git(ctx, folder, "ls-tree", "-r", "-z", t.Commit)
	if err != nil {
		return nil, fmt.Errorf("git cannot list the files of the commit: %w", err)
	}
	return t, t.list(out, false)
}

// ownObjects makes sure that the files come from the project's own repository.
// See findRepository.
func ownObjects(ctx context.Context, folder string) error {
	out, err := git(ctx, folder, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir", "--git-path", "objects")
	if err != nil {
		return err
	}
	lines := strings.Split(string(out), "\n")
	if len(lines) < 4 {
		return fmt.Errorf("%w: Git gave an unexpected answer", ErrInput)
	}
	own, err := isOwn(lines[0], lines[1], lines[2])
	if err != nil {
		return err
	}
	if own && filepath.Dir(lines[3]) == lines[2] {
		own, err = withoutLinks(lines[3])
	} else {
		own = false
	}
	if err == nil && !own {
		err = fmt.Errorf("%w: the .git entry of the project leads to another repository", ErrInput)
	}
	return err
}

func withoutLinks(folder string) (bool, error) {
	found := false
	err := filepath.WalkDir(folder, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type()&fs.ModeSymlink != 0 {
			found = true
			return fs.SkipAll
		}
		return err
	})
	return !found, err
}

// find looks up a commit, and whether its name is one of a branch or a tag.
func (t *Tree) find(ctx context.Context, name string) error {
	unknown := fmt.Errorf("%w: there is no commit, branch or tag %q", ErrInput, name)
	if strings.HasPrefix(name, "-") || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return unknown
	}
	const heads, tags = "refs/heads/", "refs/tags/"
	exists := func(ref string) bool {
		_, err := git(ctx, t.folder, "show-ref", "--verify", "--quiet", ref)
		return err == nil
	}
	target := name
	switch {
	case isCommit(name):
	case strings.HasPrefix(name, heads):
		t.Branch = strings.TrimPrefix(name, heads)
	case strings.HasPrefix(name, tags):
		t.Tag = strings.TrimPrefix(name, tags)
	default:
		branch, tag := exists(heads+name), exists(tags+name)
		switch {
		case branch && tag:
			return fmt.Errorf("%w: %q is a branch and a tag. Use %s%s or %s%s", ErrInput, name, heads, name, tags, name)
		case branch:
			t.Branch, target = name, heads+name
		case tag:
			t.Tag, target = name, tags+name
		}
	}
	t.Commit = git1(ctx, t.folder, "rev-parse", "--verify", "--quiet", target+"^{commit}")
	if !isCommit(t.Commit) {
		return unknown
	}
	text, err := git(ctx, t.folder, "cat-file", "commit", t.Commit)
	if err != nil {
		return err
	}
	head, _, _ := strings.Cut(string(text), "\n\n")
	for line := range strings.SplitSeq(head, "\n") {
		if words := strings.Fields(line); len(words) > 2 && words[0] == "committer" {
			if seconds, err := strconv.ParseInt(words[len(words)-2], 10, 64); err == nil && seconds > 0 && seconds < 1<<33 {
				t.made = time.Unix(seconds, 0)
			}
		}
	}
	return nil
}

// isCommit reports whether a text is a whole commit, in SHA-1 or SHA-256.
func isCommit(text string) bool {
	return (len(text) == 40 || len(text) == 64) && strings.Trim(text, "0123456789abcdef") == ""
}

// list reads the answer of Git. A repository can contain names that Git itself
// would never write.
func (t *Tree) list(out []byte, staged bool) error {
	for line := range strings.SplitSeq(string(out), "\x00") {
		if line == "" {
			continue
		}
		about, name, _ := strings.Cut(line, "\t")
		words := strings.Fields(about)
		if len(words) != 3 {
			return fmt.Errorf("%w: Git gave an unexpected answer", ErrInput)
		}
		file := entry{name: name, mode: words[0], object: words[2]}
		if staged {
			if words[2] != "0" {
				return fmt.Errorf("%w: %s has a merge conflict", ErrInput, name)
			}
			file.object = words[1]
		}
		inGit := slices.ContainsFunc(strings.Split(name, "/"), func(part string) bool { return strings.EqualFold(part, ".git") })
		if !filepath.IsLocal(name) || path.Clean(name) != name || inGit {
			return fmt.Errorf("%w: it has a file with the wrong name %q", ErrInput, name)
		}
		if t.files = append(t.files, file); len(t.files) > maxFiles {
			return tooLarge()
		}
	}
	slices.SortFunc(t.files, func(a, b entry) int { return strings.Compare(a.name, b.name) })
	return nil
}

// Read returns a small file, such as the recipe. It is only for a chosen commit
// or the staged changes.
func (t *Tree) Read(ctx context.Context, name string) ([]byte, error) {
	name = path.Clean(filepath.ToSlash(name))
	at, found := slices.BinarySearchFunc(t.files, name, func(file entry, name string) int { return strings.Compare(file.name, name) })
	if !found {
		return nil, &missing{"it is not in " + t.String()}
	}
	if !strings.HasPrefix(t.files[at].mode, "100") {
		return nil, fmt.Errorf("it is not a file in %s", t)
	}
	var content []byte
	err := t.contents(ctx, []entry{t.files[at]}, func(_ entry, size int64, in io.Reader) error {
		if size > 1<<20 {
			return errors.New("it is larger than 1 MB")
		}
		var err error
		content, err = io.ReadAll(in)
		return err
	})
	return content, err
}

// missing is the error for a file that the chosen state does not have.
type missing struct{ text string }

func (m *missing) Error() string        { return m.text }
func (m *missing) Is(target error) bool { return target == fs.ErrNotExist }

// String names the state for people.
func (t *Tree) String() string {
	short := t.Commit[:min(len(t.Commit), 7)]
	switch {
	case t.Input.Staged:
		return "the staged changes"
	case t.Input == (Input{}):
		return "the project's folder"
	case t.Branch != "":
		return fmt.Sprintf("the commit %s of the branch %s", short, t.Branch)
	case t.Tag != "":
		return fmt.Sprintf("the commit %s with the tag %s", short, t.Tag)
	}
	return "the commit " + short
}

// Write copies the files into a tar stream. Files that Git ignores and files
// that look like secrets are left out. The Git history is added on request.
func (t *Tree) Write(ctx context.Context, out io.Writer, history bool) (*Copy, error) {
	if t.Input == (Input{}) {
		return Write(ctx, t.folder, out, history)
	}
	result := &Copy{Commit: t.Commit, Branch: t.Branch, Tag: t.Tag, Staged: t.Input.Staged}
	buffered := bufio.NewWriterSize(out, copyFrom)
	archive, sum := tar.NewWriter(buffered), sha256.New()
	var files []entry
	var names []string
	for _, file := range t.files {
		switch {
		case looksSecret(file.name):
			result.Secrets = append(result.Secrets, file.name)
		case file.mode == "160000":
			result.Folders = append(result.Folders, file.name)
		case file.mode == "120000", strings.HasPrefix(file.mode, "100"):
			files, names = append(files, file), append(names, file.name)
		default:
			return nil, fmt.Errorf("%w: %s is neither a file, a folder nor a link", ErrInput, file.name)
		}
	}
	result.Alike = alike(names)
	err := t.contents(ctx, files, func(file entry, size int64, in io.Reader) error {
		if result.Files++; result.Bytes+size > maxBytes {
			return tooLarge()
		}
		if file.mode == "120000" {
			if size > maxLink {
				return fmt.Errorf("the link %s has a target of %d bytes", file.name, size)
			}
			target, err := io.ReadAll(in)
			if err != nil {
				return err
			}
			return addLink(file.name, string(target), archive, sum)
		}
		result.Bytes += size
		mode := int64(0o644)
		if file.mode == "100755" {
			mode = 0o755
		}
		return addFile(&tar.Header{Name: file.name, Mode: mode, Size: size, ModTime: t.made}, in, archive, sum)
	})
	if err != nil {
		return nil, err
	}
	if history {
		if err := result.history(ctx, t.folder, archive, t.Input.Commit != ""); err != nil {
			return nil, err
		}
	}
	result.Checksum = "sha256:" + hex.EncodeToString(sum.Sum(nil))
	return result, errors.Join(archive.Close(), buffered.Flush())
}

// contents reads the files from the repository, without the filters that a
// repository can configure.
func (t *Tree) contents(ctx context.Context, files []entry, use func(file entry, size int64, in io.Reader) error) error {
	if len(files) == 0 {
		return nil // A plain folder has no repository to ask.
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var list, problems bytes.Buffer
	for _, file := range files {
		list.WriteString(file.object + "\n")
	}
	command := gitCommand(ctx, t.folder, "cat-file", "--batch")
	command.Stdin, command.Stderr = &list, &problems
	out, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	if err := command.Start(); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(out, 1<<16)
	err = func() error {
		for _, file := range files {
			line, err := reader.ReadString('\n')
			if err != nil {
				return errors.Join(fmt.Errorf("%s could not be read from the repository", file.name), said(&problems))
			}
			words := strings.Fields(line)
			if len(words) != 3 || words[1] != "blob" {
				return fmt.Errorf("%w: the repository has no content for %s. It may be damaged or only partly downloaded", ErrInput, file.name)
			}
			size, err := strconv.ParseInt(words[2], 10, 64)
			if err != nil {
				return err
			}
			content := io.LimitReader(reader, size)
			if err := use(file, size, content); err != nil {
				return err
			}
			if _, err := io.Copy(io.Discard, content); err != nil {
				return err
			}
			if _, err := reader.Discard(1); err != nil {
				return err
			}
		}
		return nil
	}()
	if err != nil {
		cancel()
		_ = command.Wait()
		return err
	}
	return command.Wait()
}

// alike lists the names that differ only in the case of their letters. A Mac
// usually stores such files as one.
func alike(names []string) []string {
	seen := map[string]string{}
	var all []string
	for _, name := range names {
		lower := strings.ToLower(name)
		if other, ok := seen[lower]; ok {
			all = append(all, other, name)
		}
		seen[lower] = name
	}
	slices.Sort(all)
	return slices.Compact(all)
}

func tooLarge() error {
	return fmt.Errorf("the project is larger than %d files or %d GB. Add large folders to .gitignore", maxFiles, maxBytes>>30)
}

func addFile(header *tar.Header, in io.Reader, archive *tar.Writer, sum io.Writer) error {
	if err := begin(header, archive); err != nil {
		return err
	}
	content := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(archive, content), in, header.Size); err != nil {
		return err
	}
	note(header, content.Sum(nil), sum)
	return nil
}

// addContent is addFile for a file that was read before.
func addContent(header *tar.Header, content []byte, checksum [sha256.Size]byte, archive *tar.Writer, sum io.Writer) error {
	if err := begin(header, archive); err != nil {
		return err
	}
	note(header, checksum[:], sum)
	_, err := archive.Write(content)
	return err
}

func begin(header *tar.Header, archive *tar.Writer) error {
	header.Typeflag, header.Format = tar.TypeReg, tar.FormatPAX
	return archive.WriteHeader(header)
}

func note(header *tar.Header, checksum []byte, sum io.Writer) {
	fmt.Fprintf(sum, "file\x00%s\x00%o\x00%x\n", header.Name, header.Mode, checksum)
}

func addLink(name, target string, archive *tar.Writer, sum io.Writer) error {
	if path.IsAbs(target) || !filepath.IsLocal(filepath.Join(path.Dir(name), target)) {
		return fmt.Errorf("the link %s points outside the project, to %s. Remove it or replace it with the file", name, target)
	}
	fmt.Fprintf(sum, "link\x00%s\x00%s\n", name, target)
	return archive.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: target, Mode: 0o777, Format: tar.FormatPAX})
}
