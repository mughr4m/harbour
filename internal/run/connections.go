// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mughr4m/harbour/internal/recipe"
)

// Why Harbour contacts a site.
const (
	ForEngine = "engine"
	ForImage  = "image"
	ForPart   = "part"
	ForStep   = "step"
)

// Connection is one reason to contact sites.
type Connection struct {
	Purpose string   `json:"purpose"`
	Name    string   `json:"name"` // The image, the part or the step.
	Sites   []string `json:"sites"`
	More    bool     `json:"more_sites,omitempty"` // The registry can send the download to a server that Harbour does not know.
	Avoid   string   `json:"stopped_by"`
}

const inAdvance = "harbour fetch downloads it in advance, and harbour run --offline never downloads"

// EngineConnection is what Apple's container program downloads for itself.
var EngineConnection = Connection{
	Purpose: ForEngine, Name: "Apple's container program",
	Sites: []string{"github.com", "release-assets.githubusercontent.com", "ghcr.io", "pkg-containers.githubusercontent.com"},
	Avoid: inAdvance,
}

// registries are the sites behind the names of images. A registry sends the
// download of an image to another server.
var registries = map[string][]string{
	"docker.io": {"registry-1.docker.io", "auth.docker.io", "production.cloudfront.docker.com", "production.cloudflare.docker.com"},
	"ghcr.io":   {"ghcr.io", "pkg-containers.githubusercontent.com"},
}

// Connections lists the sites that runs of a project can contact, without
// contacting any. If a part has not been downloaded yet, its steps are unknown
// and the list is not complete.
func Connections(ctx context.Context, project, data string) (list []Connection, complete bool, err error) {
	found, err := read(ctx, project, data, nil, withLock)
	var missing *recipe.Missing
	if errors.As(err, &missing) {
		for _, origin := range missing.Parts {
			list = appendPart(list, origin)
		}
		return list, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	for _, name := range found.Images() {
		registry, _, _ := strings.Cut(name, "/")
		sites, known := registries[registry]
		if !known {
			sites = []string{registry}
		}
		list = append(list, Connection{Purpose: ForImage, Name: name, Sites: sites, More: !known, Avoid: inAdvance})
	}
	used, err := read(ctx, project, data, nil, recipe.Parts)
	if err != nil {
		return nil, false, err
	}
	for _, part := range used {
		if part.Origin != nil {
			list = appendPart(list, *part.Origin)
		}
	}
	for _, step := range found.Steps {
		var sites []string
		for _, site := range step.Network {
			sites = append(sites, site.String())
		}
		if len(sites) > 0 {
			list = append(list, Connection{Purpose: ForStep, Name: step.Name, Sites: sites, Avoid: "remove the site from network in " + recipe.FileName + ", or use harbour run --offline"})
		}
	}
	return list, true, nil
}

func appendPart(list []Connection, origin recipe.Origin) []Connection {
	one := Connection{Purpose: ForPart, Name: origin.String(), Sites: []string{origin.Host()}, Avoid: inAdvance}
	if slices.ContainsFunc(list, func(other Connection) bool { return other.Purpose == ForPart && other.Name == one.Name }) {
		return list
	}
	return append(list, one)
}
