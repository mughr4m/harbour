// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package parts downloads recipe parts from Git repositories and keeps them, so
// that later runs need no network. The address comes from a recipe and everything
// that arrives comes from a stranger, so Git runs without the settings and
// sign-ins of the owner, and never writes the files of a repository to the disk.
package parts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/gate"
	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/recipe"
)

const (
	maxTraffic = 50 << 20 // Of one download, with the history.
	maxFile    = 256 << 10
	maxTime    = 2 * time.Minute
	maxMemory  = "64m" // For a single object. A small download could otherwise unpack to a huge one.
	maxMessage = 300
)

// Store has the parts that were downloaded.
type Store struct {
	folder string

	// Tests replace these.
	listen  func(ctx context.Context, g *gate.Gate) (string, error)
	options []string
	time    time.Duration
}

// NewStore uses a folder inside Harbour's own one.
func NewStore(data string) *Store {
	return &Store{
		folder: filepath.Join(data, "parts"),
		listen: func(ctx context.Context, g *gate.Gate) (string, error) { return g.Listen(ctx, maxTraffic) },
		time:   maxTime,
	}
}

// name is the file of a part. The repository belongs to it, because a commit is
// checked against the repository that a recipe names.
func (s *Store) name(origin recipe.Origin) string {
	sum := sha256.Sum256([]byte(origin.String()))
	return filepath.Join(s.folder, hex.EncodeToString(sum[:]))
}

// Read returns a part that was downloaded before. The first line of the file is
// the checksum of the rest, so a damaged file is downloaded again.
func (s *Store) Read(origin recipe.Origin) ([]byte, error) {
	data, err := os.ReadFile(s.name(origin))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, recipe.ErrNotStored
	}
	if err != nil {
		return nil, err
	}
	sum, content, _ := bytes.Cut(data, []byte("\n"))
	if string(sum) != checksum(content) {
		return nil, recipe.ErrNotStored
	}
	return content, nil
}

func checksum(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// Fetch downloads a part.
func (s *Store) Fetch(ctx context.Context, origin recipe.Origin) error {
	content, err := s.download(ctx, origin)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("the part %s of %s could not be downloaded: %w", origin.File, origin.Repository, err)
	}
	if err := os.MkdirAll(s.folder, 0o700); err != nil {
		return err
	}
	// Two runs can download the same part, so the file appears in one piece.
	file, err := os.CreateTemp(s.folder, "new-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = fmt.Fprintf(file, "%s\n%s", checksum(content), content)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), s.name(origin))
}

func (s *Store) download(ctx context.Context, origin recipe.Origin) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, s.time)
	defer cancel()
	work, err := os.MkdirTemp("", "harbour-part-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)

	// The gate looks the site up itself, refuses private addresses and counts what
	// arrives. A redirect to another site ends there too.
	way := gate.New([]recipe.Site{{Host: origin.Host(), Port: 443}}, nil)
	proxy, err := s.listen(ctx, way)
	if err != nil {
		return nil, err
	}
	d := &download{store: s, work: work, proxy: proxy, origin: origin}
	content, err := d.file(ctx)
	if err == nil {
		return content, nil
	}
	_, received := way.Traffic()
	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("it took longer than %v", s.time)
	case received > maxTraffic:
		return nil, fmt.Errorf("the repository sent more than %d MB", maxTraffic>>20)
	}
	for _, blocked := range way.Blocked() {
		if blocked.Site == origin.Host() {
			return nil, errors.New(blocked.Reason)
		}
	}
	return nil, err
}

type download struct {
	store  *Store
	work   string
	proxy  string
	origin recipe.Origin
}

func (d *download) file(ctx context.Context) ([]byte, error) {
	if err := os.Mkdir(filepath.Join(d.work, "home"), 0o700); err != nil {
		return nil, err
	}
	if err := d.belongs(ctx); err != nil {
		return nil, err
	}
	const folder = "content"
	if err := d.create(ctx, folder); err != nil {
		return nil, err
	}
	if err := d.fetch(ctx, folder, "blob:none", d.origin.Commit); err != nil {
		return nil, err
	}
	out, err := d.git(ctx, folder, nil, "--literal-pathspecs", "ls-tree", "-z", d.origin.Commit, "--", d.origin.File)
	if err != nil {
		return nil, err
	}
	// One entry: the mode, the type, the number, a tab and the name.
	entry, name, _ := strings.Cut(strings.TrimSuffix(string(out), "\x00"), "\t")
	parts := strings.Fields(entry)
	if len(parts) != 3 || name != d.origin.File {
		return nil, errors.New("the commit has no such file")
	}
	if mode := parts[0]; mode != "100644" && mode != "100755" {
		return nil, errors.New("it is a link or a folder, and not a file")
	}
	blob := parts[2]
	if _, err := d.git(ctx, folder, nil, "cat-file", "-e", blob); err != nil {
		// Servers that can leave files out send this one alone.
		if err := d.fetch(ctx, folder, "blob:none", blob); err != nil {
			return nil, err
		}
	}
	size, err := d.git(ctx, folder, nil, "cat-file", "-s", blob)
	if err != nil {
		return nil, err
	}
	if bytes, err := strconv.ParseInt(strings.TrimSpace(string(size)), 10, 64); err != nil || bytes > maxFile {
		return nil, fmt.Errorf("the file is larger than %d KB", maxFile>>10)
	}
	return d.git(ctx, folder, nil, "cat-file", "blob", blob)
}

// belongs checks that a branch or a tag of the repository contains the commit.
// GitHub also answers with commits of other people's forks, so an address alone
// does not show whose commit it is.
func (d *download) belongs(ctx context.Context) error {
	out, err := d.git(ctx, "", nil, "ls-remote", "--", d.origin.Repository, "refs/heads/*", "refs/tags/*")
	if err != nil {
		return err
	}
	var tips strings.Builder
	for line := range strings.Lines(string(out)) {
		tip, name, _ := strings.Cut(line, "\t")
		if tip == d.origin.Commit {
			return nil
		}
		if !strings.HasSuffix(strings.TrimSpace(name), "^{}") { // The tag itself is on the list too.
			tips.WriteString(tip + "\n")
		}
	}
	const folder = "history"
	foreign := errors.New("no branch or tag of the repository contains this commit, so it could come from someone else")
	if tips.Len() == 0 {
		return foreign
	}
	if err := d.create(ctx, folder); err != nil {
		return err
	}
	// Only the commits, without any files. They are asked for by number, because
	// the names of branches are chosen by others.
	args := []string{"fetch", "-q", "--no-tags", "--no-write-fetch-head", "--filter=tree:0", "--stdin", "--", d.origin.Repository}
	if _, err := d.git(ctx, folder, strings.NewReader(tips.String()), args...); err != nil {
		return err
	}
	if kind, err := d.git(ctx, folder, nil, "cat-file", "-t", d.origin.Commit); err != nil || strings.TrimSpace(string(kind)) != "commit" {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return foreign
	}
	return nil
}

func (d *download) create(ctx context.Context, folder string) error {
	_, err := d.git(ctx, "", nil, "init", "-q", "--bare", "--template=", "--object-format=sha1", filepath.Join(d.work, folder))
	return err
}

func (d *download) fetch(ctx context.Context, folder, filter, number string) error {
	_, err := d.git(ctx, folder, nil, "fetch", "-q", "--depth=1", "--no-tags", "--no-write-fetch-head", "--filter="+filter, "--", d.origin.Repository, number)
	return err
}

// git runs one command. It knows nothing of the owner: no settings, no saved
// passwords, no hooks and no other protocol than HTTPS.
func (d *download) git(ctx context.Context, folder string, in *strings.Reader, args ...string) ([]byte, error) {
	safe := []string{
		"--no-pager", "-c", "core.hooksPath=/dev/null", "-c", "credential.helper=", "-c", "core.askPass=",
		"-c", "http.followRedirects=false", "-c", "http.proxy=http://" + d.proxy,
		"-c", "fetch.fsckObjects=true", "-c", "fetch.negotiationAlgorithm=noop", "-c", "gc.auto=0", "-c", "maintenance.auto=false",
	}
	for _, option := range d.store.options {
		safe = append(safe, "-c", option)
	}
	command := exec.CommandContext(ctx, "git", append(safe, args...)...)
	command.Dir = filepath.Join(d.work, folder)
	command.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + filepath.Join(d.work, "home"), "TMPDIR=" + d.work, "LC_ALL=C",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https",
		"GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_ALLOC_LIMIT=" + maxMemory, "GIT_CEILING_DIRECTORIES=" + d.work,
	}
	if tools := os.Getenv("DEVELOPER_DIR"); tools != "" { // On a Mac, it chooses the Git to use.
		command.Env = append(command.Env, "DEVELOPER_DIR="+tools)
	}
	if in != nil {
		command.Stdin = in
	}
	var problems bytes.Buffer
	command.Stderr = &problems
	// Git starts more programs, and all of them have to end.
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	command.WaitDelay = 5 * time.Second
	out, err := command.Output()
	if err != nil {
		return nil, explain(problems.String(), err)
	}
	return out, nil
}

// explain finds a clear message for a problem. The server can choose a part of
// the text.
func explain(text string, err error) error {
	switch {
	case strings.Contains(text, "could not read Username"):
		return errors.New("there is no public repository at this address")
	case strings.Contains(text, "returned error: 30"):
		return errors.New("the repository has moved to another address")
	case strings.Contains(text, "attempting to allocate"):
		return errors.New("the repository contains something that needs too much memory")
	case strings.Contains(text, "not our ref"):
		return errors.New("the repository has no such commit")
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	last := logsafe.Plain(logsafe.Clean(lines[len(lines)-1]))
	if last == "" {
		return err
	}
	if len(last) > maxMessage {
		last = strings.ToValidUTF8(last[:maxMessage], "") + "…"
	}
	return errors.New(last)
}
