// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/source"
)

// Environment is what a run used beside the files of the project.
type Environment struct {
	// Checksum is the same for two runs with the same images, limits, names of
	// variables, processor type and version of Harbour. It has no values of
	// variables, not even in a form that hides them.
	Checksum  string   `json:"checksum"`
	Harbour   string   `json:"harbour_version,omitempty"`
	Processor string   `json:"processor"`
	Tools     []Tool   `json:"tools,omitempty"`
	Fixed     bool     `json:"images_fixed"`        // The recipe or the lock file has the checksum of every image.
	NotFixed  []string `json:"not_fixed,omitempty"` // What can differ in the next run, for people.
}

// Tool is a tool with its exact version, as its official image names it.
type Tool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

var (
	// The official images of the tools set these variables.
	versionVariables = map[string]string{
		"go": "GOLANG_VERSION", "node": "NODE_VERSION", "php": "PHP_VERSION",
		"python": "PYTHON_VERSION", "ruby": "RUBY_VERSION", "rust": "RUST_VERSION",
	}
	toolVersion = regexp.MustCompile(`^[0-9][0-9A-Za-z._+-]{0,39}$`)
)

// environmentOf describes the environment of the run. Everything in it is known without
// another command in the machine.
func (r *runner) environmentOf(images []engine.Image) *Environment {
	found := &Environment{Harbour: r.Version, Processor: images[0].Processor, Fixed: true}
	for _, name := range r.recipe.Images() {
		if !recipe.HasChecksum(r.recipe.Exact(name)) {
			found.Fixed = false
			found.NotFixed = append(found.NotFixed, "the image "+name+", because this name can stand for other content later")
		}
	}
	checksums, variables := make([]string, len(images)), map[string]bool{}
	for i, image := range images {
		checksums[i] = image.Checksum
		for _, tool := range slices.Sorted(maps.Keys(versionVariables)) {
			version := image.Env[versionVariables[tool]]
			known := slices.ContainsFunc(found.Tools, func(other Tool) bool { return other.Name == tool })
			if !known && toolVersion.MatchString(version) {
				found.Tools = append(found.Tools, Tool{tool, version})
			}
		}
	}
	for _, step := range r.recipe.Steps {
		for name := range step.Env {
			variables[name] = true
		}
		for name := range step.Values {
			variables[name] = true
		}
		if len(step.Network) > 0 && !r.Offline {
			found.NotFixed = append(found.NotFixed, fmt.Sprintf("what the step %q gets from the internet", step.Name))
		}
	}
	found.NotFixed = append(found.NotFixed, "the clock")
	data, err := json.Marshal([]any{1, r.Version, found.Processor, checksums, found.Tools, slices.Sorted(maps.Keys(variables)), r.recipe.Limits})
	if err != nil {
		panic(err) // It holds only plain values.
	}
	sum := sha256.Sum256(data)
	found.Checksum = "sha256:" + hex.EncodeToString(sum[:])
	return found
}

// withLock reads a recipe with the checksums of its lock file, if it has one.
func withLock(content []byte, reader recipe.Reader) (*recipe.Recipe, error) {
	found, err := recipe.Parse(content, reader)
	if err != nil {
		return nil, err
	}
	content, err = reader.File(recipe.LockName)
	if errors.Is(err, fs.ErrNotExist) {
		return found, nil
	}
	if err != nil {
		return nil, recipe.Problems{{File: recipe.LockName, Code: "unreadable", Line: 1, Column: 1, Message: "the lock file cannot be read: " + err.Error()}}
	}
	lock, err := recipe.ParseLock(content)
	if err != nil {
		return nil, err
	}
	return found, found.Use(lock)
}

// Lock finds the present checksum of each image of a recipe, and downloads the
// images. It does not look at a lock file that is there.
func Lock(ctx context.Context, project, data string, images engine.Engine, say func(format string, args ...any)) (recipe.Lock, error) {
	tree, err := source.Open(ctx, project, source.Input{})
	if err != nil {
		return nil, err
	}
	found, err := prepare(ctx, project, data, tree, say, recipe.Parse)
	if err != nil {
		return nil, err
	}
	if err := images.Prepare(ctx); err != nil {
		return nil, err
	}
	lock := recipe.Lock{}
	for _, name := range found.Images() {
		if recipe.HasChecksum(name) {
			continue
		}
		say("Looking for the present content of %s.", name)
		image, err := download(ctx, images, name)
		if err != nil {
			return nil, err
		}
		// A run asks for the image by its checksum. The engine lists it under that
		// name only after another request, which then finds every part on this computer.
		// If the registry has only an image for one processor, the engine makes up the
		// whole one, and the registry knows only the checksum of the part.
		checksum := image.Checksum
		if _, err := download(ctx, images, name+"@"+checksum); err != nil {
			if checksum = image.Part; ctx.Err() != nil || checksum == "" {
				return nil, err
			}
			if _, other := download(ctx, images, name+"@"+checksum); other != nil {
				return nil, err
			}
		}
		lock[name] = checksum
	}
	return lock, nil
}

// download gets an image and describes it.
func download(ctx context.Context, images engine.Engine, name string) (engine.Image, error) {
	failure := images.Download(ctx, name)
	if ctx.Err() != nil {
		return engine.Image{}, ctx.Err()
	}
	image, err := images.Image(ctx, name)
	var wrong *engine.ProcessorError
	switch {
	case errors.As(err, &wrong):
		return image, wrong
	case failure != nil:
		return image, failure
	case err != nil:
		return image, err
	}
	return image, sameContent(name, image)
}

// sameContent compares an image with the checksum in its name. The engine does this
// as well, and a mistake there must not reach a run.
func sameContent(name string, image engine.Image) error {
	if _, checksum, ok := strings.Cut(name, "@"); ok && !image.Has(checksum) {
		return fmt.Errorf("the image %s has another checksum, %s", name, image.Checksum)
	}
	return nil
}
