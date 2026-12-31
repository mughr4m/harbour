// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/source"
)

// ready reads the recipe with its lock file. The parts that are missing are
// downloaded, or listed if the run is offline.
func ready(ctx context.Context, project, data string, tree *source.Tree, offline bool, say func(string, ...any)) (*recipe.Recipe, error) {
	if !offline {
		return prepare(ctx, project, data, tree, say, withLock)
	}
	found, err := read(ctx, project, data, tree, withLock)
	var missing *recipe.Missing
	if !errors.As(err, &missing) {
		return found, err
	}
	var names []string
	for _, origin := range missing.Parts {
		if name := "the part " + origin.File + " from " + origin.Repository; !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return nil, absent(names)
}

func absent(names []string) error {
	return stop(Refused, "the run is offline, and this computer does not have %s. To download what a run needs: harbour fetch", strings.Join(names, ", "))
}

// needed lists the images that an offline run must find on this computer.
func (r *runner) needed(recipes ...*recipe.Recipe) []string {
	if !r.Offline {
		return nil
	}
	var names []string
	for _, one := range recipes {
		for _, name := range one.Images() {
			if exact := one.Exact(name); !slices.Contains(names, exact) {
				names = append(names, exact)
			}
		}
	}
	return names
}

// present refuses an offline run that would miss an image later.
func (c *common) present(ctx context.Context, r *runner) error {
	if !r.Offline {
		return nil
	}
	var names []string
	for _, name := range c.needed {
		_, err := r.Engine.Image(ctx, name)
		var wrong *engine.ProcessorError
		switch {
		case errors.As(err, &wrong):
			return stop(Refused, "%v", wrong)
		case errors.Is(err, engine.ErrNoImage):
			names = append(names, "the image "+name)
		case err != nil:
			return err
		}
	}
	if len(names) > 0 {
		return absent(names)
	}
	for _, step := range r.recipe.Steps {
		if len(step.Network) > 0 {
			r.log.say(step.Name, "This run is offline, so the step cannot reach the %s that it names.", phrase.Plural(len(step.Network), "site", "sites"))
		}
	}
	return nil
}

// Fetch downloads the parts and images that a run of the project needs.
func Fetch(ctx context.Context, project, data string, images engine.Engine, say func(format string, args ...any)) error {
	tree, err := source.Open(ctx, project, source.Input{})
	if err != nil {
		return err
	}
	found, err := prepare(ctx, project, data, tree, say, withLock)
	if err != nil {
		return err
	}
	if err := images.Prepare(ctx); err != nil {
		return err
	}
	for _, name := range found.Images() {
		exact := found.Exact(name)
		image, err := images.Image(ctx, exact)
		if errors.Is(err, engine.ErrNoImage) {
			say("Downloading %s.", name)
			_, err = download(ctx, images, exact)
		} else if err == nil {
			err = sameContent(exact, image)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
