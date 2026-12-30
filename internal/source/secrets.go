// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

const (
	maxSecretFiles = 100
	maxSecretFile  = 64 << 10
	maxSecrets     = 500
	minSecret      = 8  // Shorter values are too common in ordinary text.
	minRandom      = 20 // For a value whose name does not say that it is secret.
)

// Known are the secret values of a project. They stay in memory, and are used
// only to hide them in the log.
type Known struct {
	Values []string
	Files  int      // With at least one value.
	Unread []string // Files that could not be read.
	More   bool     // A limit was reached.
}

// Secrets reads the values in the files that look like secrets, also in those
// that Git ignores. Files in ignored folders are not looked for.
func (t *Tree) Secrets(ctx context.Context) (*Known, error) {
	names, _, inGit, err := list(ctx, t.folder)
	if err != nil {
		return nil, err
	}
	if inGit {
		out, err := git(ctx, t.folder, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
		if err != nil {
			return nil, fmt.Errorf("git cannot list the ignored files of the project: %w", err)
		}
		names = append(names, strings.Split(string(out), "\x00")...)
	}
	names = slices.DeleteFunc(names, func(name string) bool { return strings.HasSuffix(name, "/") || !looksSecret(name) })
	slices.Sort(names)
	names = slices.Compact(names)

	root, err := os.OpenRoot(t.folder)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	known, found := &Known{}, &finder{users: map[string]bool{}}
	var parts [][]string // The values of each file.
	add := func(name string, content []byte) {
		found.values = nil
		found.file(path.Base(name), content)
		parts = append(parts, found.values)
	}
	if len(names) > maxSecretFiles {
		names, known.More = names[:maxSecretFiles], true
	}
	for _, name := range names {
		content, err := readSmall(root, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			known.Unread = append(known.Unread, name)
			continue
		}
		add(name, content)
	}

	// A chosen commit can have older values.
	var chosen []entry
	for _, file := range t.files {
		if looksSecret(file.name) && strings.HasPrefix(file.mode, "100") && len(chosen) < maxSecretFiles {
			chosen = append(chosen, file)
		}
	}
	err = t.contents(ctx, chosen, func(file entry, size int64, in io.Reader) error {
		if size > maxSecretFile {
			known.Unread = append(known.Unread, file.name)
			return nil
		}
		content, err := io.ReadAll(in)
		if err == nil {
			add(file.name, content)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, values := range parts {
		values = slices.DeleteFunc(values, func(value string) bool { return found.users[value] })
		if len(values) > 0 {
			known.Files++
		}
		known.Values = append(known.Values, values...)
	}
	slices.Sort(known.Values)
	known.Values = slices.Compact(known.Values)
	if len(known.Values) > maxSecrets {
		known.Values, known.More = known.Values[:maxSecrets], true
	}
	slices.Sort(known.Unread)
	known.Unread = slices.Compact(known.Unread)
	return known, nil
}

// readSmall reads a file of the project. It does not wait for a pipe, and does
// not follow a link out of the project.
func readSmall(root *os.Root, name string) ([]byte, error) {
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSecretFile {
		return nil, errors.New("it is not a small file")
	}
	return io.ReadAll(io.LimitReader(file, maxSecretFile))
}

// finder collects the values of files.
type finder struct {
	values []string
	users  map[string]bool // Names of users and databases, which are often also a test password.
}

var (
	assignment  = regexp.MustCompile(`^\s*(?:export\s+)?["']?([A-Za-z_][\w.-]*)["']?\s*[:=]\s*(.+)$`)
	inAddress   = regexp.MustCompile(`://[^\s/:@"']*:([^\s/@"']+)@`)
	base64Line  = regexp.MustCompile(`^[A-Za-z0-9+/=]{20,}$`)
	netrc       = regexp.MustCompile(`(?:^|\s)password\s+(\S+)`)
	hexadecimal = regexp.MustCompile(`^[0-9a-fA-F]{32,}$`)
	oneWord     = regexp.MustCompile(`^[A-Za-z0-9+/=_-]+$`)

	secretParts = []string{"PASSWORD", "PASSWD", "PASSPHRASE", "SECRET", "TOKEN", "APIKEY", "CREDENTIAL", "WEBHOOK"}
	secretWords = []string{"KEY", "KEYS", "PASS", "PWD", "PRIVATE", "AUTH", "SALT"}
	// A name that ends with one of these describes a secret and is none.
	aboutWords = []string{"URL", "URI", "PATH", "FILE", "DIR", "HOST", "PORT", "NAME", "ID", "TYPE", "PROVIDER", "METHOD", "ALGORITHM", "ISSUER", "AUDIENCE", "EXPIRES", "EXPIRY", "TTL", "REGION", "ENABLED"}
	userWords  = []string{"USER", "USERNAME", "NAME", "DB", "DATABASE", "HOST"}
	ordinary   = []string{"password", "postgres", "changeme", "change-me", "development", "production", "localhost", "undefined", "disabled", "required", "username", "database"}
)

func (f *finder) file(name string, content []byte) {
	if !utf8.Valid(content) || strings.ContainsRune(string(content), 0) {
		return // A program would not print such a file.
	}
	text := strings.TrimPrefix(string(content), "\ufeff")
	var object any
	if json.Unmarshal([]byte(text), &object) == nil {
		f.object("", object)
		return
	}
	f.text(name, text)
	if strings.Contains(text, `\n`) {
		// A key with several lines is often written in one.
		f.text(name, strings.ReplaceAll(text, `\n`, "\n"))
	}
}

func (f *finder) object(name string, value any) {
	switch value := value.(type) {
	case map[string]any:
		for name, inside := range value {
			f.object(name, inside)
		}
	case []any:
		for _, inside := range value {
			f.object(name, inside)
		}
	case string:
		if strings.Contains(value, "\n") {
			f.text("", value)
			return
		}
		f.addresses(value)
		f.value(name, value)
	}
}

func (f *finder) text(file, text string) {
	inKey := false
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if inKey {
			if bare := strings.Trim(line, `"',`); base64Line.MatchString(bare) {
				f.values = append(f.values, bare)
			}
			inKey = !strings.Contains(line, "-----END")
			continue
		}
		if _, after, found := strings.Cut(line, "-----BEGIN"); found {
			inKey = strings.Contains(after, "PRIVATE KEY") && !strings.Contains(after, "-----END")
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		f.addresses(line)
		switch strings.ToLower(file) {
		case ".netrc":
			for _, match := range netrc.FindAllStringSubmatch(line, -1) {
				f.add(match[1])
			}
			continue
		case ".pgpass":
			if parts := strings.SplitN(line, ":", 5); len(parts) == 5 {
				f.add(strings.NewReplacer(`\:`, ":", `\\`, `\`).Replace(parts[4]))
			}
			continue
		}
		if match := assignment.FindStringSubmatch(line); match != nil {
			f.value(match[1], bare(match[2]))
		}
	}
}

// bare removes the quotes or the comment of a value.
func bare(value string) string {
	value = strings.TrimSpace(value)
	if quote := value[:min(1, len(value))]; quote == `"` || quote == "'" {
		if inside, _, found := strings.Cut(value[1:], quote); found {
			return inside
		}
		return value[1:]
	}
	value, _, _ = strings.Cut(value, " #")
	return strings.TrimRight(value, " \t,;")
}

func (f *finder) addresses(line string) {
	for _, match := range inAddress.FindAllStringSubmatch(line, -1) {
		f.add(match[1])
		if plain, err := url.PathUnescape(match[1]); err == nil && plain != match[1] {
			f.add(plain)
		}
	}
}

// value decides by the name of a value whether it is a secret.
func (f *finder) value(name, value string) {
	words := words(name)
	last := ""
	if len(words) > 0 {
		last = words[len(words)-1]
	}
	if slices.Contains(userWords, last) {
		f.users[value] = true
	}
	joined := strings.Join(words, "")
	secret := slices.ContainsFunc(secretParts, func(part string) bool { return strings.Contains(joined, part) }) ||
		slices.ContainsFunc(words, func(word string) bool { return slices.Contains(secretWords, word) })
	if slices.Contains(aboutWords, last) && !slices.Contains(words, "WEBHOOK") {
		secret = false
	}
	if secret || looksRandom(value) {
		f.add(value)
	}
}

func (f *finder) add(value string) {
	command := strings.HasPrefix(value, "$") || strings.HasPrefix(value, "`")
	if len(value) >= minSecret && !command && !slices.Contains(ordinary, strings.ToLower(value)) {
		f.values = append(f.values, value)
	}
}

// words cuts a name such as "privateKey" or "DB_PASSWORD" into its words.
func words(name string) []string {
	var spaced strings.Builder
	lower := false
	for _, r := range name {
		if lower && unicode.IsUpper(r) {
			spaced.WriteByte(' ')
		}
		lower = unicode.IsLower(r) || unicode.IsDigit(r)
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			r = ' '
		}
		spaced.WriteRune(unicode.ToUpper(r))
	}
	return strings.Fields(spaced.String())
}

func looksRandom(value string) bool {
	if strings.HasPrefix(value, "eyJ") && len(value) >= minRandom {
		return true // A JSON Web Token.
	}
	if hexadecimal.MatchString(strings.ReplaceAll(value, "-", "")) {
		return true
	}
	return len(value) >= minRandom && oneWord.MatchString(value) && !strings.HasPrefix(value, "/") &&
		strings.ContainsFunc(value, unicode.IsUpper) && strings.ContainsFunc(value, unicode.IsLower) && strings.ContainsFunc(value, unicode.IsDigit)
}
