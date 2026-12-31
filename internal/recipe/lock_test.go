// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

func sum(letter string) string { return "sha256:" + strings.Repeat(letter, 64) }

func TestLockText(t *testing.T) {
	lock := Lock{"docker.io/library/python:3.13": sum("a"), "ghcr.io/owner/name:tag": sum("b"), "localhost.example.org:5000/x": sum("c")}
	read, err := ParseLock(lock.Text())
	if err != nil || !maps.Equal(read, lock) {
		t.Errorf("%v %v\n%s", read, err, lock.Text())
	}
}

func TestWrongLocks(t *testing.T) {
	for text, code := range map[string]string{
		"damaged":                            "wrong-type",
		"":                                   "empty",
		"[":                                  "syntax",
		"version: 2\nimages: {}":             "unsupported-version",
		"images: {}":                         "missing-version",
		"version: 1":                         "missing-images",
		"version: 1\nimages: []":             "wrong-type",
		"version: 1\nimages: {a: sha256:12}": "wrong-checksum",
		"version: 1\nimages: {a: [" + sum("a") + "]}":                                 "wrong-checksum",
		"version: 1\nimages: {a: other.example/evil@" + sum("a") + "}":                "wrong-checksum",
		"version: 1\nimages: {a: " + strings.ToUpper(sum("a")) + "}":                  "wrong-checksum",
		"version: 1\nimages:\n  a: " + sum("a") + "\n  a: " + sum("b"):                "repeated-key",
		"version: 1\nimages: &x {a: " + sum("a") + "}":                                "alias",
		"version: 1\nimages: {}\nregistry: other.example":                             "unknown-key",
		"version: 1\nimages: {}\n---\nversion: 1":                                     "several-documents",
		"version: 1\nimages: {a: " + sum("a") + "}\n#" + strings.Repeat("x", maxSize): "too-large",
	} {
		_, err := ParseLock([]byte(text))
		var problems Problems
		if !errors.As(err, &problems) || problems[0].Code != code || problems[0].File != LockName || problems[0].Fix != relock {
			t.Errorf("%.60q: %v instead of %s", text, err, code)
		}
	}
}

func TestLockedRecipe(t *testing.T) {
	read := func(text string) *Recipe {
		t.Helper()
		recipe, err := Parse([]byte("version: 1\nsteps: [{run: a}]\n"+text), nil)
		if err != nil {
			t.Fatal(err)
		}
		return recipe
	}
	const python, golang = "docker.io/library/python:3.13", "docker.io/library/golang:1.27"
	one := read("tools: {python: '3.13'}")
	open := one.Checksum()
	if err := one.Use(Lock{python: sum("a"), golang: sum("b")}); err != nil {
		t.Fatal(err)
	}
	if one.Exact(python) != python+"@"+sum("a") || one.Exact(golang) != golang || len(one.Locked) != 1 {
		t.Errorf("only images of the recipe count: %v", one.Locked)
	}
	first := one.Checksum()
	if err := one.Use(Lock{python: sum("b")}); err != nil || one.Checksum() == first || first == open {
		t.Error("the checksum of the recipe covers the lock", err)
	}

	err := read("tools: {python: '3.14'}").Use(Lock{python: sum("a")})
	var problems Problems
	if !errors.As(err, &problems) || problems[0].Code != "not-locked" || !strings.Contains(problems[0].Message, "python:3.14") {
		t.Errorf("a tool that is not in the lock: %v", err)
	}

	itself := read("image: debian:13@" + sum("c"))
	if err := itself.Use(Lock{}); err != nil || itself.Exact(itself.Image) != itself.Image {
		t.Errorf("a name with a checksum needs no lock: %v", err)
	}

	several := read("tools: {python: ['3.12', '3.13'], go: '1.27'}")
	names := several.Images()
	if want := []string{"docker.io/library/python:3.12-trixie", "docker.io/library/golang:1.27-trixie", "docker.io/library/python:3.13-trixie"}; !slices.Equal(names, want) {
		t.Fatalf("%q", names)
	}
	lock := Lock{names[0]: sum("a"), names[1]: sum("b"), names[2]: sum("c")}
	if err := several.Use(lock); err != nil {
		t.Fatal(err)
	}
	second := several.For(several.Versions[1])
	if want := map[string]string{names[1]: sum("b"), names[2]: sum("c")}; !maps.Equal(second.Locked, want) {
		t.Errorf("a version has only its own images: %v", second.Locked)
	}
	before := second.Checksum()
	lock[names[0]] = sum("d")
	if err := several.Use(lock); err != nil || several.For(several.Versions[1]).Checksum() != before {
		t.Error("another version does not matter", err)
	}
}
