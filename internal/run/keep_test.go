// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const report = `<testsuite><testcase name="good"/><testcase name="bad"><failure message="it broke"/></testcase></testsuite>`

func entry(name, content string) *tar.Header {
	return &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o755, Size: int64(len(content)), Format: tar.FormatPAX}
}

func pack(t *testing.T, files ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for i := 0; i < len(files); i += 2 {
		if err := w.WriteHeader(entry(files[i], files[i+1])); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(files[i+1]))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestKeepAndReports(t *testing.T) {
	passing := strings.Replace(report, `<failure message="it broke"/>`, "", 1)
	for name, test := range map[string]struct {
		step   string
		sent   []string
		want   Status
		reason string
		kept   int
	}{
		"kept":            {"{run: a, keep: [dist]}", []string{"dist/a", "1", "dist/b", "2"}, Passed, "", 2},
		"not created":     {"{run: a, keep: [dist, x.txt]}", []string{"dist/a", "1"}, Failed, "did not create x.txt", 1},
		"kept on failure": {"{run: fail, keep: [shots, x.txt]}", []string{"shots/a", "1"}, Failed, "exit code 7", 1},
		"good report":     {"{run: a, reports: [r.xml]}", []string{"r.xml", passing}, Passed, "", 0},
		"both":            {"{run: a, keep: [r.xml], reports: [r.xml]}", []string{"r.xml", passing}, Passed, "", 1},
		"failed test":     {"{run: fail, reports: [r.xml]}", []string{"r.xml", report}, Failed, "exit code 7 and 1 failed test", 0},
		"hidden failure":  {"{run: a, reports: [r.xml]}", []string{"r.xml", report}, Failed, "without an error, but", 0},
		"no report":       {"{run: a, reports: [r.xml]}", nil, Failed, "did not write its test report", 0},
		"no tests":        {"{run: a, reports: [r.xml]}", []string{"r.xml", "<testsuite/>"}, Failed, "contains no tests", 0},
		"broken report":   {"{run: a, reports: [r.xml]}", []string{"r.xml", "<testsuite>"}, Failed, "could not be read", 0},
		"outside":         {"{run: a, keep: [dist]}", []string{"../dist/a", "1"}, Failed, "outside the project", 0},
		"absolute":        {"{run: a, keep: [dist]}", []string{"/dist/a", "1"}, Failed, "outside the project", 0},
		"control code":    {"{run: a, keep: [dist]}", []string{"dist/\x1b[2J", "1"}, Failed, "control characters", 0},
		"git folder":      {"{run: a, keep: [dist]}", []string{"dist/.GIT/config", "1"}, Failed, "can start programs", 0},
		"not asked for":   {"{run: a, keep: [dist]}", []string{"other", "1"}, Broken, "not asked for", 0},
		"twice":           {"{run: a, keep: [dist]}", []string{"dist/a", "1", "dist/a", "2"}, Broken, "not asked for", 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{sent: pack(t, test.sent...)}
			result := Run(t.Context(), Options{Folder: project(t, "steps: ["+test.step+"]"), Data: t.TempDir(), Engine: f})
			if result.Status != test.want || !strings.Contains(result.Reason, test.reason) {
				t.Errorf("%s: %s", result.Status, result.Reason)
			}
			if len(result.Files) != test.kept {
				t.Errorf("kept %+v", result.Files)
			}
			stored, _ := filepath.Glob(filepath.Join(result.Folder, "files", "*"))
			hidden, _ := filepath.Glob(filepath.Join(result.Folder, "files", ".*"))
			if len(stored) != test.kept || len(hidden) != 0 {
				t.Errorf("on disk: %v %v", stored, hidden)
			}
		})
	}
}

// A machine that lies about sizes or never stops sending must not fill the disk.
func TestHostileStream(t *testing.T) {
	header := func(h *tar.Header) []byte {
		var out bytes.Buffer
		if err := tar.NewWriter(&out).WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	huge := entry("dist/a", "")
	huge.Size = 2 << 30
	var many []string
	for i := range maxKeptFiles + 1 {
		many = append(many, "dist/"+strings.Repeat("a", i%200+1)+string(rune('a'+i/200)), "")
	}
	var links bytes.Buffer
	for i := range maxLinks + 1 {
		_ = tar.NewWriter(&links).WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "dist/" + strconv.Itoa(i), Linkname: "-"})
	}
	for name, test := range map[string]struct {
		sent   []byte
		reason string
	}{
		"too many links": {links.Bytes(), "more than 1000 links"},
		"huge file":      {header(huge), "more than"},
		"too many files": {pack(t, many...), "more than"},
		"cut file":       {header(entry("dist/a", "12345")), "EOF"},
		"device":         {header(&tar.Header{Typeflag: tar.TypeChar, Name: "dist/a"}), "not a file"},
		"hard link":      {header(&tar.Header{Typeflag: tar.TypeLink, Name: "dist/a", Linkname: "/etc/passwd"}), "not a file"},
		"garbage":        {bytes.Repeat([]byte("x"), 2048), "invalid tar"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{sent: test.sent}
			result := Run(t.Context(), Options{Folder: project(t, "steps: [{run: a, keep: [dist]}]"), Data: t.TempDir(), Engine: f})
			if result.Status == Passed || !strings.Contains(result.Reason, test.reason) {
				t.Errorf("%s: %s", result.Status, result.Reason)
			}
			if f.destroyed != 1 {
				t.Error("the machine was not removed")
			}
		})
	}
	t.Run("endless padding", func(t *testing.T) {
		f := &fake{sent: pack(t, "dist/a", "1"), endless: true}
		result := Run(t.Context(), Options{Folder: project(t, "steps: [{run: a, keep: [dist]}]"), Data: t.TempDir(), Engine: f})
		if len(result.Files) != 1 {
			t.Errorf("%s: %s", result.Status, result.Reason)
		}
	})
}

func TestFindAndExport(t *testing.T) {
	data := t.TempDir()
	if _, err := Find(data, ""); err == nil {
		t.Error("a run was found in an empty folder")
	}
	f := &fake{sent: pack(t, "dist/a/run.sh", "one", "dist/same", "one", "r.xml", report)}
	made := Run(t.Context(), Options{Folder: project(t, "steps: [{name: T, run: fail, keep: [dist], reports: [r.xml]}]"), Data: data, Engine: f})
	for _, id := range []string{"", made.ID, made.ID[:18]} {
		if found, err := Find(data, id); err != nil || found.ID != made.ID || found.Tests.Failures[0].Message != "it broke" || found.Tests.Failures[0].Step != "T" {
			t.Fatalf("%q: %+v, %v", id, found, err)
		}
	}
	for _, id := range []string{"..", "../x", "99"} {
		if _, err := Find(data, id); err == nil {
			t.Errorf("%q was found", id)
		}
	}
	var tests []struct{ Name string }
	text, err := os.ReadFile(filepath.Join(made.Folder, "tests.json"))
	if err != nil || json.Unmarshal(text, &tests) != nil || len(tests) != 2 {
		t.Errorf("tests.json: %v %s", err, text)
	}

	target := filepath.Join(t.TempDir(), "out")
	if err := Export(made, target); err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(filepath.Join(target, "dist/a/run.sh")); err != nil || string(text) != "one" {
		t.Errorf("%s %v", text, err)
	}
	if err := Export(made, target); err == nil {
		t.Error("files were copied over existing ones")
	}
	stored := filepath.Join(made.Folder, "files", made.Files[0].SHA256)
	if err := os.WriteFile(stored, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	target = filepath.Join(t.TempDir(), "out")
	if err := Export(made, target); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("a changed file was not noticed: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(target, "dist/a/*")); len(left) != 0 {
		t.Errorf("the damaged file was left: %v", left)
	}
}

func TestPruneBySize(t *testing.T) {
	folder := t.TempDir()
	for _, name := range []string{"1", "2", "3"} {
		if err := os.MkdirAll(filepath.Join(folder, name, "files"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(folder, name, "result.json"), nil, 0o644)
		_ = os.WriteFile(filepath.Join(folder, name, "files", "x"), make([]byte, 1000), 0o644)
	}
	for _, test := range []struct {
		bytes int64
		left  int
	}{{3000, 3}, {2500, 2}, {10, 1}} {
		if err := prune(folder, 100, test.bytes); err != nil {
			t.Fatal(err)
		}
		if left, _ := endedSets(folder); len(left) != test.left || filepath.Base(left[len(left)-1][0]) != "3" {
			t.Errorf("limit %d: %v", test.bytes, left)
		}
	}
}

// send writes what the test prepared, like the helper would.
func (f *fake) send(out io.Writer) error {
	if _, err := out.Write(f.sent); err != nil {
		return err
	}
	for f.endless {
		if _, err := out.Write(make([]byte, 1<<20)); err != nil {
			return err
		}
	}
	return nil
}
