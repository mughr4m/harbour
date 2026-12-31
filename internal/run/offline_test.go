// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"slices"
	"strings"
	"testing"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/source"
)

func TestOfflineRun(t *testing.T) {
	const python, golang = "docker.io/library/python:3.13-trixie", "docker.io/library/golang:1.27-trixie"
	const old = "docker.io/library/python:3.12-trixie"
	present := func(names ...string) map[string]engine.Image {
		images := map[string]engine.Image{}
		for _, name := range names {
			images[name] = content("a")
		}
		return images
	}
	foreign := present(python, golang)
	other := foreign[golang]
	other.Part = ""
	foreign[golang] = other
	const several = "tools: {python: ['3.12', '3.13'], go: '1.27'}\nsteps: [{name: Get, run: a, network: [example.org]}]"
	for name, test := range map[string]struct {
		recipe, only string
		images       map[string]engine.Image
		status       Status
		missing      []string
	}{
		"everything is there":     {several, "", present(python, old, golang), Passed, nil},
		"every image is missing":  {several, "", present(), Refused, []string{old, golang, python}},
		"one image is missing":    {several, "", present(old, golang), Refused, []string{python}},
		"only the chosen version": {several, "python 3.12", present(old, golang), Passed, nil},
		"another processor":       {"tools: {python: '3.13', go: '1.27'}\nsteps: [{run: a}]", "", foreign, Refused, nil},
		"a part is missing":       {"image: debian:13\nparts:\n  p: {git: https://parts.invalid/a, commit: 0123456789012345678901234567890123456789, file: p.yml}\nsteps: [{use: p}]", "", present(), Refused, []string{"the part p.yml from https://parts.invalid/a"}},
	} {
		// Everything could be downloaded, so a run that tries it would pass.
		f := &fake{images: test.images, registry: present(python, old, golang)}
		var log strings.Builder
		result := Run(t.Context(), Options{Folder: toolRecipe(t, test.recipe), Only: test.only, Offline: true, Data: t.TempDir(), Engine: f, Emit: func(e Event) { log.WriteString(e.Text + "\n") }})
		if result.Status != test.status || len(f.downloads) != 0 || !result.Offline {
			t.Errorf("%s: %s %s, downloads %v, offline %t", name, result.Status, result.Reason, f.downloads, result.Offline)
			continue
		}
		if test.status == Refused && len(f.started) != 0 {
			t.Errorf("%s: %d machines were started", name, len(f.started))
		}
		for _, one := range test.missing {
			if !strings.Contains(result.Reason, one) || !strings.Contains(result.Reason, "harbour fetch") {
				t.Errorf("%s: %q is not in %s", name, one, result.Reason)
			}
		}
		if test.status == Passed {
			if !strings.Contains(log.String(), "the step cannot reach the site") {
				t.Errorf("%s: the log says nothing about the site:\n%s", name, &log)
			}
			for _, one := range result.Versions {
				if !one.Offline || slices.ContainsFunc(one.Environment.NotFixed, func(text string) bool { return strings.Contains(text, "internet") }) {
					t.Errorf("%s: %+v", name, one.Environment)
				}
			}
		}
	}
}

func TestFetch(t *testing.T) {
	folder, data := project(t, "steps: [{run: a}]"), t.TempDir()
	image := content("a")
	exact := fakeImage + "@" + image.Checksum
	writeLock(t, folder, map[string]string{fakeImage: image.Checksum})
	f := &fake{images: map[string]engine.Image{}, registry: map[string]engine.Image{exact: image}}
	for range 2 {
		if err := Fetch(t.Context(), folder, data, f, quiet); err != nil || !slices.Equal(f.downloads, []string{exact}) {
			t.Fatalf("%v, downloads %v", err, f.downloads)
		}
	}
	if result := Run(t.Context(), Options{Folder: folder, Offline: true, Data: data, Engine: f}); result.Status != Passed {
		t.Errorf("%s %s", result.Status, result.Reason)
	}
	f.images[exact] = content("b")
	if err := Fetch(t.Context(), folder, data, f, quiet); err == nil || !strings.Contains(err.Error(), "another checksum") {
		t.Errorf("other content: %v", err)
	}
	said := 0
	missing := toolRecipe(t, "image: debian:13\nparts:\n  p: {git: https://parts.invalid/a, commit: 0123456789012345678901234567890123456789, file: p.yml}\nsteps: [{use: p}]")
	if _, err := Prepare(t.Context(), missing, data, source.Input{}, true, func(string, ...any) { said++ }); err == nil || said != 0 {
		t.Errorf("an offline run tried to get a part: %v, %d messages", err, said)
	}
}
