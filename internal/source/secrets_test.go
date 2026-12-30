// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package source

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSecretValuesOfAFile(t *testing.T) {
	// Invented values. The code scanner of the repository looks for real ones.
	keyLine, mixed, digits, token := strings.Repeat("Ab1+", 12), strings.Repeat("Ab1_", 8), strings.Repeat("01ab", 8), "eyJ"+strings.Repeat("Ab1.", 8)+"x"
	begin, end := "-----BEGIN "+"PRIVATE KEY-----", "-----END "+"PRIVATE KEY-----"
	for name, test := range map[string]struct {
		file, text string
		want       []string
	}{
		"variables": {".env", "# API_KEY=commented-out\nexport API_KEY=abcd-efgh # a comment\nDB_PASSWORD=\"with spaces # inside\"\nauthToken='single quoted'\nSECRET=short\nNODE_ENV=development\nPORT=3000\n",
			[]string{"abcd-efgh", "single quoted", "with spaces # inside"}},
		"ordinary values": {".env", "AUTH_PROVIDER=some-provider\nTOKEN_URL=https://example.org/token\nKEY_PATH=/home/me/file\nJWT_SECRET=development\nAPP_TITLE=My application\nSITE=https://www.example.org/a/page\nAUTH_SECRET=$(read it)\nPOSTGRES_USER=the-tester\nPOSTGRES_PASSWORD=the-tester\n", nil},
		"random values": {".env", "ONE=" + mixed + "\nTWO=" + digits + "\nTHREE=" + token + "\nVERSION=1.2.3-rc1\n",
			[]string{digits, mixed, token}},
		"addresses": {".env", "DATABASE_URL=postgres://me:p%40ssword-1@localhost/db\nLOCAL=postgres://postgres:postgres@localhost\nALERT_WEBHOOK_URL=https://hooks.example.org/a/b\n",
			[]string{"https://hooks.example.org/a/b", "p%40ssword-1", "p@ssword-1"}},
		"credentials of git": {".git-credentials", "https://me:token-of-me@example.org\n", []string{"token-of-me"}},
		"netrc":              {".netrc", "machine example.org login me password hunter2-hunter2\n", []string{"hunter2-hunter2"}},
		"pgpass":             {".pgpass", "localhost:5432:db:me:colon\\:inside\n", []string{"colon:inside"}},
		"pypirc":             {".pypirc", "[pypi]\nusername = __token__\npassword = pypi-token-1\n", []string{"pypi-token-1"}},
		"json":               {"credentials.json", `{"type": "service_account", "private_key": "` + begin + `\n` + keyLine + `\n` + end + `\n", "a": [{"client_secret": "json-secret"}], "token_uri": "https://example.org/token"}`, []string{keyLine, "json-secret"}},
		"key":                {"server.key", strings.Replace(begin, "PRIVATE", "RSA PRIVATE", 1) + "\nProc-Type: 4,ENCRYPTED\n\n" + keyLine + "\r\nshort==\n" + end + "\n", []string{keyLine}},
		"key in one line":    {".env", `K="` + begin + `\n` + keyLine + `\n` + end + `"`, []string{keyLine}},
		"certificate":        {"ca.pem", "-----BEGIN CERTIFICATE-----\n" + keyLine + "\n-----END CERTIFICATE-----\n", nil},
		"binary":             {"store.p12", "KEY=abcdefgh\x00\n", nil},
	} {
		folder := t.TempDir()
		put(t, folder, map[string]string{test.file: test.text, "a.txt": "API_KEY=not-in-a-secret-file"})
		known, err := (&Tree{folder: folder}).Secrets(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(test.want)
		if !slices.Equal(known.Values, test.want) {
			t.Errorf("%s: %q, want %q", name, known.Values, test.want)
		}
		if (known.Files == 1) != (len(test.want) > 0) || known.More || len(known.Unread) > 0 {
			t.Errorf("%s: %+v", name, known)
		}
	}
}

func TestWhereSecretsAreLookedFor(t *testing.T) {
	folder := t.TempDir()
	run(t, folder, "init", "-q", "-b", "main")
	put(t, folder, map[string]string{".env": "KEY=value-in-old-commit", ".gitignore": ".env.local\nnode_modules/\n"})
	run(t, folder, "add", ".")
	run(t, folder, "commit", "-q", "-m", "first")
	put(t, folder, map[string]string{".env": "KEY=value-in-folder", ".env.local": "KEY=value-ignored", "node_modules/a/.env": "KEY=value-of-a-package", "sub/.env": "KEY=value-below", "big.key": strings.Repeat("x", maxSecretFile+1)})
	outside := filepath.Join(t.TempDir(), "outside")
	put(t, filepath.Dir(outside), map[string]string{"outside": "KEY=value-outside"})
	if err := os.Symlink(outside, filepath.Join(folder, "link.key")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(folder, "pipe.key"), 0o600); err != nil {
		t.Fatal(err)
	}
	for input, want := range map[Input][]string{
		{}:               {"value-below", "value-ignored", "value-in-folder"},
		{Commit: "main"}: {"value-below", "value-ignored", "value-in-folder", "value-in-old-commit"},
	} {
		tree, err := Open(t.Context(), folder, input)
		if err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		known, err := tree.Secrets(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(known.Values)
		if !slices.Equal(known.Values, want) {
			t.Errorf("%+v: %q", input, known.Values)
		}
		if !slices.Equal(known.Unread, []string{"big.key", "link.key"}) && !slices.Equal(known.Unread, []string{"big.key", "link.key", "pipe.key"}) {
			t.Errorf("%+v: not read: %q", input, known.Unread)
		}
		if time.Since(started) > 5*time.Second {
			t.Error("a pipe stopped the search")
		}
	}
}
