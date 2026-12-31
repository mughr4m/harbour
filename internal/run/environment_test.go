// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/source"
)

const fakeImage = "docker.io/library/test"

func content(letter string, env ...string) engine.Image {
	image := engine.Image{Checksum: "sha256:" + strings.Repeat(letter, 64), Part: "sha256:" + strings.Repeat("0", 64), Processor: "arm64", Env: map[string]string{}}
	for _, variable := range env {
		name, value, _ := strings.Cut(variable, "=")
		image.Env[name] = value
	}
	return image
}

func quiet(string, ...any) {}

func writeLock(t *testing.T, folder string, lock recipe.Lock) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(folder, recipe.LockName), lock.Text(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The name of the image gets other content between the runs. With a lock file,
// it does not matter, and the second run needs no download.
func TestLockedImageStays(t *testing.T) {
	old, changed := content("a"), content("b")
	folder, data := project(t, "steps: [{run: a}]"), t.TempDir()
	f := &fake{images: map[string]engine.Image{}, registry: map[string]engine.Image{fakeImage: old, fakeImage + "@" + old.Checksum: old}}
	lock, err := Lock(t.Context(), folder, data, f, quiet)
	if err != nil || !maps.Equal(lock, recipe.Lock{fakeImage: old.Checksum}) {
		t.Fatalf("%v %v", lock, err)
	}
	writeLock(t, folder, lock)

	f.registry = nil // Without a connection.
	f.images[fakeImage], f.downloads = changed, nil
	for range 2 {
		result := Run(t.Context(), Options{Folder: folder, Data: data, Engine: f})
		if result.Status != Passed || result.ImageChecksum != old.Checksum || !result.Environment.Fixed || len(f.downloads) != 0 {
			t.Fatalf("%s %s, %s, downloads %v", result.Status, result.Reason, result.ImageChecksum, f.downloads)
		}
		if used := f.started[len(f.started)-1].Image; used != fakeImage+"@"+old.Checksum {
			t.Errorf("the machine used %s", used)
		}
	}

	f.registry = map[string]engine.Image{fakeImage: changed, fakeImage + "@" + changed.Checksum: changed}
	if lock, err = Lock(t.Context(), folder, data, f, quiet); err != nil || lock[fakeImage] != changed.Checksum {
		t.Errorf("a new lock has the new content: %v %v", lock, err)
	}
}

// Some registries have an image for one processor, without a list of all of them.
func TestLockOfAnImageForOneProcessor(t *testing.T) {
	image := content("a")
	f := &fake{images: map[string]engine.Image{}, registry: map[string]engine.Image{fakeImage: image, fakeImage + "@" + image.Part: image}}
	folder := project(t, "steps: [{run: a}]")
	lock, err := Lock(t.Context(), folder, t.TempDir(), f, quiet)
	if err != nil || lock[fakeImage] != image.Part {
		t.Fatalf("%v %v", lock, err)
	}
	writeLock(t, folder, lock)
	f.registry = nil
	if result := Run(t.Context(), Options{Folder: folder, Data: t.TempDir(), Engine: f}); result.Status != Passed || !result.Environment.Fixed {
		t.Errorf("%s %s", result.Status, result.Reason)
	}
}

func TestWrongImages(t *testing.T) {
	good, bad := content("a"), content("b")
	exact := fakeImage + "@" + good.Checksum
	foreign := content("a")
	foreign.Part = ""
	for name, test := range map[string]struct {
		images, registry map[string]engine.Image
		status           Status
		reason           string
	}{
		"downloaded with other content": {map[string]engine.Image{}, map[string]engine.Image{exact: bad}, Broken, "has another checksum"},
		"saved with other content":      {map[string]engine.Image{exact: bad}, nil, Broken, "has another checksum"},
		"no longer there":               {map[string]engine.Image{fakeImage: good}, nil, Broken, "no internet"},
		"other processor":               {map[string]engine.Image{}, map[string]engine.Image{exact: foreign}, Refused, "does not support the processor of this computer, which is arm64. It supports amd64"},
		"other processor, saved":        {map[string]engine.Image{exact: foreign}, nil, Refused, "does not support the processor"},
	} {
		folder := project(t, "steps: [{run: a}]")
		writeLock(t, folder, recipe.Lock{fakeImage: good.Checksum})
		f := &fake{images: test.images, registry: test.registry}
		result := Run(t.Context(), Options{Folder: folder, Data: t.TempDir(), Engine: f})
		if result.Status != test.status || !strings.Contains(result.Reason, test.reason) || len(f.started) != 0 {
			t.Errorf("%s: %s %s, %d machines", name, result.Status, result.Reason, len(f.started))
		}
	}

	// A checksum in the recipe can also be that of the part for one processor.
	f := &fake{images: map[string]engine.Image{fakeImage + "@" + good.Part: good}}
	folder := toolRecipe(t, "image: test@"+good.Part+"\nsteps: [{run: a}]")
	if result := Run(t.Context(), Options{Folder: folder, Data: t.TempDir(), Engine: f}); result.Status != Passed || !result.Environment.Fixed {
		t.Errorf("%s %s", result.Status, result.Reason)
	}
	if _, err := Lock(t.Context(), project(t, "steps: [{run: a}]"), t.TempDir(), &fake{images: map[string]engine.Image{}, registry: map[string]engine.Image{fakeImage: foreign}}, quiet); !errors.As(err, new(*engine.ProcessorError)) {
		t.Errorf("a lock for an image without this processor: %v", err)
	}
}

func TestLockFileOfTheChosenState(t *testing.T) {
	folder := project(t, "steps: [{run: a}]")
	git(t, folder, "init", "-q", "-b", "main")
	git(t, folder, "add", ".")
	git(t, folder, "commit", "-q", "-m", "without a lock file")
	git(t, folder, "tag", "open")
	writeLock(t, folder, recipe.Lock{fakeImage: content("a").Checksum})
	git(t, folder, "add", ".")
	if err := os.WriteFile(filepath.Join(folder, recipe.LockName), []byte("damaged"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fake{images: map[string]engine.Image{fakeImage: content("b"), fakeImage + "@" + content("a").Checksum: content("a")}}
	for _, test := range []struct {
		input    source.Input
		status   Status
		checksum string
	}{
		{source.Input{Commit: "open"}, Passed, content("b").Checksum},
		{source.Input{Staged: true}, Passed, content("a").Checksum},
		{source.Input{}, Invalid, ""},
	} {
		result := Run(t.Context(), Options{Folder: folder, Input: test.input, Data: t.TempDir(), Engine: f})
		if result.Status != test.status || result.ImageChecksum != test.checksum {
			t.Errorf("%+v: %s %s %s", test.input, result.Status, result.Reason, result.ImageChecksum)
		}
		if test.status == Invalid && (len(result.Problems) != 1 || result.Problems[0].File != recipe.LockName) {
			t.Errorf("%+v", result.Problems)
		}
	}
	if _, err := Load(folder, t.TempDir()); err == nil {
		t.Error("harbour check accepts a damaged lock file")
	}
}

func TestEnvironment(t *testing.T) {
	const golang, python, node = "docker.io/library/golang:1.27", "docker.io/library/python:3.13", "docker.io/library/node:24"
	images := map[string]engine.Image{
		golang:                 content("a", "GOLANG_VERSION=1.27.5"),
		python:                 content("b", "PYTHON_VERSION=3.13.18", "LANG=C"),
		node:                   content("c", "NODE_VERSION=24\x1b[2J"),
		python + "-trixie":     content("b", "PYTHON_VERSION=3.13.18"),
		golang + "-trixie":     content("a", "GOLANG_VERSION=1.27.5", "PYTHON_VERSION=2.7"),
		"docker.io/library/go": content("a", "GOLANG_VERSION=1.27.5"),
	}
	see := func(version, text string) (*Environment, *fake) {
		t.Helper()
		f := &fake{images: images}
		result := Run(t.Context(), Options{Folder: toolRecipe(t, text), Data: t.TempDir(), Version: version, Engine: f})
		if result.Status != Passed {
			t.Fatalf("%s: %s", text, result.Reason)
		}
		return result.Environment, f
	}
	const steps = "\nsteps: [{run: a, env: {TOKEN: one}}]"
	first, f := see("v1", "tools: {go: '1.27'}"+steps)
	if !slices.Equal(first.Tools, []Tool{{"go", "1.27.5"}}) || first.Processor != "arm64" || first.Harbour != "v1" || first.Fixed {
		t.Errorf("%+v", first)
	}
	if want := []string{"the image " + golang + ", because this name can stand for other content later", "the clock"}; !slices.Equal(first.NotFixed, want) {
		t.Errorf("%q", first.NotFixed)
	}
	if f.env["LANG"] != "C.UTF-8" || f.env["TZ"] != "UTC" {
		t.Errorf("%v", f.env)
	}
	for text, same := range map[string]bool{
		"tools: {go: '1.27'}" + steps:                                           true,
		"image: go" + steps:                                                     true, // Another name for the same content.
		"tools: {go: '1.27'}\nsteps: [{run: b, env: {TOKEN: two}}]":             true, // No value, and nothing that depends on one.
		"tools: {go: '1.27'}\nsteps: [{run: a, env: {OTHER: one}}]":             false,
		"tools: {go: '1.27'}\nlimits: {memory: 2 GB}" + steps:                   false,
		"tools: {python: '3.13'}" + steps:                                       false,
		"tools: {go: '1.27', python: '3.13'}" + steps:                           false,
		"tools: {go: '1.27'}\nsteps: [{run: a, env: {TOKEN: one, OTHER: two}}]": false,
	} {
		if other, _ := see("v1", text); (other.Checksum == first.Checksum) != same {
			t.Errorf("%s: the same is %v", text, !same)
		}
	}
	if newer, _ := see("v2", "tools: {go: '1.27'}"+steps); newer.Checksum == first.Checksum {
		t.Error("another version of Harbour gives the same checksum")
	}
	if strange, _ := see("", "tools: {node: '24'}"+steps); strange.Tools != nil {
		t.Errorf("a version that is none: %q", strange.Tools)
	}
	two, _ := see("", "tools: {python: '3.13', go: '1.27'}\nsteps: [{name: Get, run: a, network: [example.org]}]")
	if !slices.Equal(two.Tools, []Tool{{"python", "3.13.18"}, {"go", "1.27.5"}}) || !slices.Contains(two.NotFixed, `what the step "Get" gets from the internet`) {
		t.Errorf("%+v", two)
	}
	if _, f = see("", "tools: {python: '3.13'}\nsteps: [{run: a, env: {TZ: Asia/Tokyo}}]"); f.env["TZ"] != "Asia/Tokyo" || f.env["LANG"] != "" {
		t.Errorf("the recipe and the image come first: %v", f.env)
	}
}
