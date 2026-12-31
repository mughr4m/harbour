// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// LockName is the file next to the recipe that fixes the content of its images.
const LockName = "harbour.lock"

const relock = "To write the file again: harbour lock"

var checksumPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Lock holds the checksum for each name of an image. The name of an image can point
// to other content later, and a checksum cannot.
type Lock map[string]string

// ParseLock reads a lock file. It is as untrusted as the recipe. It only holds
// checksums for names, so it cannot add an image or another place to get one from.
func ParseLock(data []byte) (Lock, error) {
	p := &parser{file: LockName}
	lock := Lock{}
	if document := p.document(data, "the lock file"); document != nil {
		fields := p.fields(document, "a lock file", []string{"version", "images"})
		if document.Kind == yaml.MappingNode {
			p.format(document, fields["version"], "the lock file")
			p.checksums(document, fields["images"], lock)
		}
	}
	if len(p.problems) == 0 {
		return lock, nil
	}
	for i := range p.problems {
		p.problems[i].Fix = relock
	}
	return nil, p.sorted()
}

// checksums reads the images of a lock file.
func (p *parser) checksums(document, images *yaml.Node, lock Lock) {
	if images == nil {
		p.add(document, "missing-images", "the lock file has no images", "")
		return
	}
	if images.Kind != yaml.MappingNode {
		p.add(images, "wrong-type", "\"images\" must be a list of \"name: checksum\" lines", "")
		return
	}
	for i := 0; i+1 < len(images.Content); i += 2 {
		name, value := images.Content[i], images.Content[i+1]
		if lock[name.Value] != "" {
			p.add(name, "repeated-key", fmt.Sprintf("%q appears twice", name.Value), "")
		}
		if value.Kind != yaml.ScalarNode || !checksumPattern.MatchString(value.Value) {
			p.add(value, "wrong-checksum", fmt.Sprintf("%q has no valid checksum", name.Value), "")
		}
		lock[name.Value] = value.Value
	}
}

// Text is the content of the file.
func (l Lock) Text() []byte {
	var text strings.Builder
	text.WriteString("# This file fixes the images of harbour.yml. Commit both files.\n# To update it: harbour lock\nversion: 1\nimages:\n")
	for _, name := range slices.Sorted(maps.Keys(l)) {
		fmt.Fprintf(&text, "  %s: %s\n", name, l[name])
	}
	return []byte(text.String())
}

// Images returns the name of every image that the recipe uses, each one once.
func (r *Recipe) Images() []string {
	names := append([]string{r.Image}, r.MoreImages...)
	for _, version := range r.Versions {
		names = append(append(names, version.Image), version.MoreImages...)
	}
	var images []string
	for _, name := range names {
		if name != "" && !slices.Contains(images, name) {
			images = append(images, name)
		}
	}
	return images
}

// HasChecksum reports whether the name of an image contains its checksum.
func HasChecksum(image string) bool { return strings.Contains(image, "@") }

// Use takes the checksums for the images of the recipe. An image without one is
// a mistake, because a run would otherwise be fixed only in part.
func (r *Recipe) Use(lock Lock) error {
	var problems Problems
	locked := map[string]string{}
	for _, name := range r.Images() {
		switch {
		case HasChecksum(name):
		case lock[name] == "":
			problems = append(problems, Problem{File: LockName, Code: "not-locked", Line: 1, Column: 1, Message: "there is no checksum for " + name, Fix: relock})
		default:
			locked[name] = lock[name]
		}
	}
	if len(problems) > 0 {
		return problems
	}
	r.Locked = locked
	return nil
}

// Exact returns the name of an image with its checksum, if there is one.
func (r *Recipe) Exact(image string) string {
	if checksum := r.Locked[image]; checksum != "" {
		return image + "@" + checksum
	}
	return image
}
