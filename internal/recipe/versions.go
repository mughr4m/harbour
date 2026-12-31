// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	maxVersions = 20 // One run.
	maxProduct  = 1000
	maxValue    = 50 // Bytes, because the values name the version.
)

// Version is one combination of the values that a recipe lists.
type Version struct {
	Name       string            `json:"name"`
	Image      string            `json:"image"`
	MoreImages []string          `json:"more_images,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	values     []string
}

// Has reports whether a text is the name of the version or one of its values.
func (v *Version) Has(text string) bool { return v.Name == text || slices.Contains(v.values, text) }

// For is the recipe of one version, which has no lists. A variable that a step
// sets itself keeps the value of the step.
func (r *Recipe) For(v Version) *Recipe {
	one := *r
	one.Image, one.MoreImages, one.Versions, one.Steps = v.Image, v.MoreImages, nil, slices.Clone(r.Steps)
	for i := range one.Steps {
		env := make(map[string]string, len(v.Env)+len(one.Steps[i].Env))
		maps.Copy(env, v.Env)
		maps.Copy(env, one.Steps[i].Env)
		for name := range one.Steps[i].Values {
			delete(env, name)
		}
		one.Steps[i].Env = env
	}
	one.Locked = nil
	for _, name := range one.Images() {
		if checksum := r.Locked[name]; checksum != "" {
			if one.Locked == nil {
				one.Locked = map[string]string{}
			}
			one.Locked[name] = checksum
		}
	}
	return &one
}

// axis is a list of values where a recipe usually has one. The steps run once
// for each of them.
type axis struct {
	key    string
	node   *yaml.Node
	values []string
	images []string // For each value, if it chooses an image.
	place  int      // Of that image in the list of all images.
}

func (a *axis) name(at int) string {
	switch {
	case a.key == "image":
		return a.values[at]
	case a.images != nil:
		return a.key + " " + a.values[at]
	}
	return a.key + "=" + a.values[at]
}

// list reads the values of a list. Each one is part of a name that is shown to
// people.
func (p *parser) list(key string, node *yaml.Node) *axis {
	a := &axis{key: key, node: node}
	if len(node.Content) == 0 || len(node.Content) > maxVersions {
		p.add(node, "wrong-list", fmt.Sprintf("the list of %q must have 1 to %d values", key, maxVersions), "")
		return a
	}
	for _, item := range node.Content {
		value := p.line(item, "a value of "+key)
		switch {
		case value == "":
		case len(value) > maxValue:
			p.add(item, "wrong-list", fmt.Sprintf("a value in the list of %q can have %d bytes", key, maxValue), "")
		case slices.Contains(a.values, value):
			p.add(item, "repeated-value", fmt.Sprintf("%q appears twice in the list of %q", value, key), "Keep one of them.")
		default:
			a.values = append(a.values, value)
		}
	}
	return a
}

// split separates the image of the machine from those of the other tools.
func split(images []string) (first string, others []string) {
	if len(images) < 2 {
		return strings.Join(images, ""), nil
	}
	return images[0], images[1:]
}

// versions combines the lists. The first list changes slowest.
func (p *parser) versions(images []string, axes []*axis, exclude *yaml.Node) []Version {
	if exclude != nil && len(axes) == 0 {
		p.add(exclude, "wrong-exclude", "\"exclude\" needs a list of values in \"tools\", \"image\" or \"env\"", "Example: python: [\"3.12\", \"3.13\"]")
	}
	without := p.excluded(axes, exclude)
	if len(axes) == 0 || len(p.problems) > 0 {
		return nil
	}
	product := 1
	for _, a := range axes {
		if product *= len(a.values); product > maxProduct {
			break
		}
	}
	var versions []Version
	for number := 0; number < product && product <= maxProduct; number++ {
		places, rest := make([]int, len(axes)), number
		for i := len(axes) - 1; i >= 0; i-- {
			places[i], rest = rest%len(axes[i].values), rest/len(axes[i].values)
		}
		if slices.ContainsFunc(without, func(unwanted map[int]int) bool {
			for i, place := range unwanted {
				if places[i] != place {
					return false
				}
			}
			return true
		}) {
			continue
		}
		version, used := Version{Env: map[string]string{}}, slices.Clone(images)
		names := make([]string, len(axes))
		for i, a := range axes {
			names[i] = a.name(places[i])
			value := a.values[places[i]]
			version.values = append(version.values, value)
			if a.images != nil {
				used[a.place] = a.images[places[i]]
			} else {
				version.Env[a.key] = value
			}
		}
		version.Name = strings.Join(names, ", ")
		version.Image, version.MoreImages = split(used)
		versions = append(versions, version)
	}
	switch {
	case product > maxProduct || len(versions) > maxVersions:
		p.add(axes[0].node, "too-many-versions", fmt.Sprintf("the lists make more than %d versions, which is the most for one run", maxVersions), "Shorten a list, or leave out combinations with \"exclude\".")
	case len(versions) == 0:
		p.add(exclude, "wrong-exclude", "\"exclude\" leaves no version", "Remove one of its entries.")
	}
	return versions
}

// excluded reads the combinations to leave out. Each one names a value for some
// of the lists, by their places.
func (p *parser) excluded(axes []*axis, node *yaml.Node) []map[int]int {
	if node == nil || len(axes) == 0 {
		return nil
	}
	const example = "Example: [{python: \"3.12\", DATABASE: sqlite}]"
	if node.Kind != yaml.SequenceNode || len(node.Content) == 0 || len(node.Content) > maxProduct {
		p.add(node, "wrong-type", "\"exclude\" must be a list of combinations", example)
		return nil
	}
	keys := make([]string, len(axes))
	for i, a := range axes {
		keys[i] = a.key
	}
	var all []map[int]int
	for _, item := range node.Content {
		if len(p.problems) == maxProblems {
			return nil
		}
		fields := p.fields(item, "\"exclude\"", keys)
		if item.Kind == yaml.MappingNode && len(item.Content) == 0 {
			p.add(item, "wrong-exclude", "this entry would leave out every version", example)
		}
		unwanted := map[int]int{}
		for i, a := range axes {
			value := fields[a.key]
			if value == nil {
				continue
			}
			text := p.line(value, "a value of "+a.key)
			if unwanted[i] = slices.Index(a.values, text); unwanted[i] < 0 && text != "" {
				p.add(value, "wrong-exclude", fmt.Sprintf("%q is not in the list of %q", text, a.key), "Use one of: "+strings.Join(a.values, ", ")+".")
			}
		}
		all = append(all, unwanted)
	}
	return all
}
