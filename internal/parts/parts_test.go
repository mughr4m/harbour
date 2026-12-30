// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package parts

import (
	"bufio"
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/gate"
	"github.com/mughr4m/harbour/internal/recipe"
)

const partText = "version: 1\nsteps: [{run: ls}]\n"

// site is a Git server with a repository, reached as https://example.com.
type site struct {
	*httptest.Server
	t       *testing.T
	folder  string
	mu      sync.Mutex
	headers []http.Header
	handler http.HandlerFunc // Answers in place of Git.
}

func (s *site) git(args ...string) string {
	s.t.Helper()
	command := exec.Command("git", args...)
	command.Dir = filepath.Join(s.folder, "shop")
	command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.org", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.org")
	out, err := command.CombinedOutput()
	if err != nil {
		s.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (s *site) write(name, text string) {
	s.t.Helper()
	file := filepath.Join(s.folder, "shop", name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *site) commit() string {
	s.t.Helper()
	s.git("add", "-A")
	s.git("commit", "-q", "--allow-empty", "-m", "change")
	return s.git("rev-parse", "HEAD")
}

func newSite(t *testing.T) (*site, *Store) {
	t.Helper()
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("this Git has no server: ", err)
	}
	s := &site{t: t, folder: t.TempDir()}
	if err := os.Mkdir(filepath.Join(s.folder, "shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.git("init", "-q", "-b", "main")
	s.git("config", "uploadpack.allowFilter", "true")
	s.git("config", "uploadpack.allowAnySHA1InWant", "true") // As GitHub does.
	program := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + s.folder, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_GLOBAL=/dev/null"}, InheritEnv: []string{"PATH"}, Stderr: io.Discard}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.headers = append(s.headers, r.Header.Clone())
		handler := s.handler
		s.mu.Unlock()
		if handler != nil {
			handler(w, r)
			return
		}
		program.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	authority := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(authority, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStore(t.TempDir())
	store.options = []string{"http.sslCAInfo=" + authority}
	store.listen = func(ctx context.Context, _ *gate.Gate) (string, error) {
		return leadTo(ctx, s.Listener.Addr().String())
	}
	return s, store
}

// leadTo is a proxy that connects example.com to a server of the test, and
// nothing else. The gate would refuse its private address.
func leadTo(ctx context.Context, server string) (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	context.AfterFunc(ctx, func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				in := bufio.NewReader(conn)
				request, err := http.ReadRequest(in)
				if err != nil || request.Method != http.MethodConnect || request.Host != "example.com:443" {
					_, _ = io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\n\r\n")
					return
				}
				out, err := net.Dial("tcp", server)
				if err != nil {
					return
				}
				defer out.Close()
				_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
				go func() { _, _ = io.Copy(out, in); out.Close() }()
				_, _ = io.Copy(conn, out)
			}()
		}
	}()
	return listener.Addr().String(), nil
}

func at(commit, file string) recipe.Origin {
	return recipe.Origin{Repository: "https://example.com/shop", Commit: commit, File: file}
}

func TestFetch(t *testing.T) {
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	s, store := newSite(t)
	s.write("ci/node.yml", partText)
	first := s.commit()
	s.write("ci/node.yml", "changed")
	s.commit()
	s.git("checkout", "-q", "--detach")
	s.write("ci/node.yml", "tagged")
	tagged := s.commit()
	s.git("tag", "-a", "-m", "x", "v1")
	s.git("checkout", "-q", "main")

	for want, origin := range map[string]recipe.Origin{partText: at(first, "ci/node.yml"), "tagged": at(tagged, "ci/node.yml")} {
		if _, err := store.Read(origin); !errors.Is(err, recipe.ErrNotStored) {
			t.Errorf("before the download: %v", err)
		}
		// Several runs can ask at the same time.
		var group sync.WaitGroup
		for range 3 {
			group.Go(func() {
				if err := store.Fetch(t.Context(), origin); err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
		if got, err := store.Read(origin); err != nil || string(got) != want {
			t.Errorf("%q, %v", got, err)
		}
	}

	// Later reads need no server, and a damaged copy does not count.
	s.Close()
	origin := at(first, "ci/node.yml")
	if got, err := store.Read(origin); err != nil || string(got) != partText {
		t.Errorf("offline: %q, %v", got, err)
	}
	other := origin
	other.Repository = "https://example.org/shop"
	if _, err := store.Read(other); !errors.Is(err, recipe.ErrNotStored) {
		t.Errorf("another repository got the same file: %v", err)
	}
	if err := os.WriteFile(store.name(origin), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(origin); !errors.Is(err, recipe.ErrNotStored) {
		t.Errorf("a damaged file was used: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(temporary, "harbour-part-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	if left, _ := filepath.Glob(filepath.Join(store.folder, "new-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

// Everything in a repository can be made by a stranger.
func TestFetchRefuses(t *testing.T) {
	s, store := newSite(t)
	s.write("real.yml", partText)
	s.write("folder.yml/a", "a")
	s.write("large.yml", strings.Repeat("#", maxFile+1))
	s.write("huge.yml", strings.Repeat("\x00", 80<<20)) // About 80 KB on its way here.
	if err := os.Symlink("/etc/hosts", filepath.Join(s.folder, "shop", "link.yml")); err != nil {
		t.Fatal(err)
	}
	tip := s.commit()
	s.git("update-index", "--add", "--cacheinfo", "160000,"+tip+",module.yml")
	s.git("commit", "-q", "-m", "module")
	tip = s.git("rev-parse", "HEAD")
	s.git("checkout", "-q", "--detach")
	s.write("real.yml", "from a stranger")
	loose := s.commit()
	s.git("checkout", "-q", "main")

	for name, test := range map[string]struct {
		origin recipe.Origin
		want   string
	}{
		"in no branch":   {at(loose, "real.yml"), "no branch or tag"},
		"no commit":      {at(strings.Repeat("1", 40), "real.yml"), "no branch or tag"},
		"a tree":         {at(s.git("rev-parse", tip+"^{tree}"), "real.yml"), "no branch or tag"},
		"no file":        {at(tip, "missing.yml"), "no such file"},
		"link":           {at(tip, "link.yml"), "it is a link or a folder"},
		"folder":         {at(tip, "folder.yml"), "it is a link or a folder"},
		"submodule":      {at(tip, "module.yml"), "it is a link or a folder"},
		"pattern":        {at(tip, "re*.yml"), "no such file"},
		"large":          {at(tip, "large.yml"), "larger than 256 KB"},
		"huge":           {at(tip, "huge.yml"), "too much memory"},
		"no repository":  {recipe.Origin{Repository: "https://example.com/other", Commit: tip, File: "real.yml"}, "could not be downloaded"},
		"another server": {recipe.Origin{Repository: "https://example.org/shop", Commit: tip, File: "real.yml"}, "could not be downloaded"},
	} {
		t.Run(name, func(t *testing.T) {
			err := store.Fetch(t.Context(), test.origin)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("want %q, got %v", test.want, err)
			}
			if _, err := store.Read(test.origin); !errors.Is(err, recipe.ErrNotStored) {
				t.Errorf("it was stored: %v", err)
			}
		})
	}
	if err := store.Fetch(t.Context(), at(tip, "real.yml")); err != nil {
		t.Errorf("the good file of the same commit: %v", err)
	}
}

func TestFetchAnswers(t *testing.T) {
	s, store := newSite(t)
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the redirect was followed") }))
	defer other.Close()
	for name, test := range map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"redirect": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+r.URL.String(), http.StatusMovedPermanently)
		}, "has moved"},
		"sign-in": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("WWW-Authenticate", "Basic realm=x")
			w.WriteHeader(http.StatusUnauthorized)
		}, "no public repository"},
		"silence": {func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, "longer than"},
		"nonsense": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "\x1b[31m"+strings.Repeat("x", 5000))
		}, "could not be downloaded"},
	} {
		t.Run(name, func(t *testing.T) {
			s.mu.Lock()
			s.handler = test.handler
			s.mu.Unlock()
			store.time = maxTime
			if name == "silence" {
				store.time = time.Second
			}
			err := store.Fetch(t.Context(), at(strings.Repeat("1", 40), "a.yml"))
			if err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "\x1b") || len(err.Error()) > 500 {
				t.Errorf("want %q, got %v", test.want, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	s.mu.Lock()
	s.handler = func(_ http.ResponseWriter, r *http.Request) { cancel(); <-r.Context().Done() }
	s.mu.Unlock()
	if err := store.Fetch(ctx, at(strings.Repeat("1", 40), "a.yml")); !errors.Is(err, context.Canceled) {
		t.Errorf("after a stop: %v", err)
	}
}

// The recipe chooses the address, so the server must not get a password, and the
// settings of the owner must not start a program.
func TestFetchIsAnonymous(t *testing.T) {
	home := t.TempDir()
	mark := filepath.Join(home, "ran")
	helper := "!touch '" + mark + "'; echo username=me; echo password=secret"
	settings := "[credential]\n\thelper = \"" + helper + "\"\n[core]\n\taskPass = " + mark + "\n[http]\n\textraHeader = \"X-Owner: me\"\n[url \"https://example.net/\"]\n\tinsteadOf = https://example.com/\n"
	for name, text := range map[string]string{".gitconfig": settings, ".netrc": "machine example.com login me password secret\n"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, store := newSite(t)
	s.write("a.yml", partText)
	commit := s.commit()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_ASKPASS", mark)
	t.Setenv("SSH_ASKPASS", mark)
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "*")
	if err := store.Fetch(t.Context(), at(commit, "a.yml")); err != nil {
		t.Error(err)
	}
	s.mu.Lock()
	s.handler = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", "Basic realm=x")
		w.WriteHeader(http.StatusUnauthorized)
	}
	s.mu.Unlock()
	if err := store.Fetch(t.Context(), at(strings.Repeat("1", 40), "a.yml")); err == nil {
		t.Error("a private repository was read")
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("a program of the owner's settings ran")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.headers) < 4 {
		t.Errorf("only %d requests", len(s.headers))
	}
	for _, header := range s.headers {
		if header.Get("Authorization") != "" || header.Get("X-Owner") != "" {
			t.Errorf("the server got %v", header)
		}
	}
}

func TestMessagesAreClean(t *testing.T) {
	got := explain("first\nremote: \x1b[31mred\x07 "+strings.Repeat("ü", 400), errors.New("x")).Error()
	if strings.ContainsAny(got, "\x1b\x07\n") || len(got) > maxMessage+5 || !strings.Contains(got, "red") {
		t.Errorf("%q", got)
	}
	if got := explain("", errors.New("no git")).Error(); got != "no git" {
		t.Errorf("%q", got)
	}
}

// The real gate refuses an address in a private network.
func TestPrivateAddress(t *testing.T) {
	origin := recipe.Origin{Repository: "https://127.0.0.1/shop", Commit: strings.Repeat("1", 40), File: "a.yml"}
	if err := NewStore(t.TempDir()).Fetch(t.Context(), origin); err == nil || !strings.Contains(err.Error(), "private address") {
		t.Error(err)
	}
}
