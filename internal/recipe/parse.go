// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mughr4m/harbour/internal/pick"
	"github.com/mughr4m/harbour/internal/schedule"
)

const (
	maxSize  = 256 << 10
	maxSteps = 100
	maxSites = 100
	maxFiles = 50 // Patterns in one list.

	// A reader needs the first mistakes, not thousands of them.
	maxProblems = 50
)

var (
	recipeKeys = []string{"version", "name", "image", "tools", "limits", "history", "env", "network", "exclude", "fail_fast", "schedule", "parts", "steps"}
	limitKeys  = []string{"cpus", "memory", "disk", "time"}
	stepKeys   = []string{"name", "run", "dir", "network", "env", "root", "time", "keep", "reports", "needs", "if", "outputs"}
	ifKeys     = []string{"changed", "branch"}

	// Reserved keys have a planned meaning. Naming them in an error is more
	// helpful than calling them unknown, and it keeps them free.
	reservedKeys = []string{"arch", "background", "cache", "defaults", "groups", "inputs",
		"matrix", "retry", "secrets", "services", "shell", "versions"}

	// Each tool has an official image that contains it.
	// Every image of a tool exists with this version of Debian. It counts when a
	// recipe has several tools.
	debian = "trixie"

	toolImages = map[string]string{
		"go":     "docker.io/library/golang",
		"node":   "docker.io/library/node",
		"php":    "docker.io/library/php",
		"python": "docker.io/library/python",
		"ruby":   "docker.io/library/ruby",
		"rust":   "docker.io/library/rust",
	}

	// The official images name their version of Debian at the end of the tag. Only
	// those of Node.js have "slim" behind it.
	debianPattern  = regexp.MustCompile(`\b(bullseye|bookworm|trixie)(-slim)?$`)
	imagePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(:[0-9]{1,5})?(/[a-z0-9]+([._-]+[a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(@sha256:[0-9a-f]{64})?$`)
	versionPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)
	envPattern     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	hostPattern    = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9]$`)
	sizePattern    = regexp.MustCompile(`^([0-9]{1,6}) ?(MB|GB)$`)
)

type parser struct {
	problems Problems
	file     string // The file of a part. Empty for the recipe itself.
	read     Reader
	missing  []Origin         // Parts that have to be downloaded.
	known    map[string]*part // Nil inside a part, which cannot use another one.
	missed   bool             // A step names a part that does not exist.
	listed   []string         // The variables with a list of values.
	requests []request        // Of the step that is read now.
}

// Parse reads a recipe and returns its resolved form, or a Problems value that
// lists every mistake. The reader finds the parts that the recipe uses.
func Parse(data []byte, read Reader) (*Recipe, error) {
	p := &parser{read: read, known: map[string]*part{}}
	document := p.document(data, "the recipe")
	if document == nil {
		return nil, p.problems
	}
	recipe := p.recipe(document)
	if len(p.problems) > 0 {
		return nil, p.sorted()
	}
	return recipe, nil
}

// sorted returns the problems in the order of the files. If nothing is wrong
// except that parts have to be downloaded, the error says which ones.
func (p *parser) sorted() error {
	slices.SortStableFunc(p.problems, func(a, b Problem) int {
		return cmp.Or(strings.Compare(a.File, b.File), a.Line-b.Line, a.Column-b.Column)
	})
	if len(p.missing) == len(p.problems) {
		return &Missing{Parts: p.missing, Problems: p.problems}
	}
	return p.problems
}

// document reads the one YAML document of a file, or notes why it cannot.
func (p *parser) document(data []byte, what string) *yaml.Node {
	if len(data) > maxSize {
		p.add(nil, "too-large", fmt.Sprintf("%s is larger than %d KB", what, maxSize>>10), "Move long scripts into files of the project.")
		return nil
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if errors.Is(err, io.EOF) {
			p.add(nil, "empty", what+" is empty", "Start with \"version: 1\" and a list of steps.")
		} else {
			p.syntax(err)
		}
		return nil
	}
	var second yaml.Node
	if err := decoder.Decode(&second); !errors.Is(err, io.EOF) {
		p.add(nil, "several-documents", "the file holds more than one document", "Remove the \"---\" line and what follows it.")
		return nil
	}
	if !p.plain(&document) {
		return nil
	}
	return document.Content[0]
}

func (p *parser) add(node *yaml.Node, code, message, fix string) {
	problem := Problem{File: p.file, Code: code, Line: 1, Column: 1, Message: message, Fix: fix}
	if node != nil {
		problem.Line, problem.Column = node.Line, node.Column
	}
	if len(p.problems) < maxProblems {
		p.problems = append(p.problems, problem)
	}
}

var linePattern = regexp.MustCompile(`^yaml: (?:line (\d+): )?(.*)$`)

func (p *parser) syntax(err error) {
	message, line := err.Error(), 1
	if match := linePattern.FindStringSubmatch(message); match != nil {
		message = match[2]
		if n, err := strconv.Atoi(match[1]); err == nil {
			line = n
		}
	}
	p.problems = append(p.problems, Problem{File: p.file, Code: "syntax", Line: line, Column: 1, Message: "this is not valid YAML: " + message})
}

// plain refuses anchors, aliases and tags. They can make a small file grow
// without limit and hide what a recipe does.
func (p *parser) plain(node *yaml.Node) bool {
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		p.add(node, "alias", "anchors and aliases are not allowed", "Write the value out in each place.")
		return false
	}
	if node.Style&yaml.TaggedStyle != 0 {
		p.add(node, "tag", "YAML tags are not allowed", "Remove the part that starts with \"!\".")
		return false
	}
	for _, child := range node.Content {
		if !p.plain(child) {
			return false
		}
	}
	return true
}

// fields reads a mapping. Unknown, repeated and planned keys are mistakes.
func (p *parser) fields(node *yaml.Node, what string, allowed []string) map[string]*yaml.Node {
	found := map[string]*yaml.Node{}
	if node.Kind != yaml.MappingNode {
		p.add(node, "wrong-type", what+" must be a list of \"key: value\" lines", "")
		return found
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		name := key.Value
		switch {
		case found[name] != nil:
			p.add(key, "repeated-key", fmt.Sprintf("%q appears twice in %s", name, what), "Keep one of them.")
		case slices.Contains(allowed, name):
			found[name] = value
		case slices.Contains(reservedKeys, name):
			p.add(key, "planned-key", fmt.Sprintf("%q is planned, but this version of Harbour does not support it yet", name), "Remove it for now.")
		default:
			fix := "Allowed here: " + strings.Join(allowed, ", ") + "."
			if near := closest(name, allowed); near != "" {
				fix = fmt.Sprintf("Did you mean %q?", near)
			}
			p.add(key, "unknown-key", fmt.Sprintf("%q is not a key of %s", name, what), fix)
		}
	}
	return found
}

// format checks the version of the format.
func (p *parser) format(file, version *yaml.Node, what string) {
	if version == nil {
		p.add(file, "missing-version", what+" has no version", "Add \"version: 1\" as the first line.")
	} else if version.Value != strconv.Itoa(Format) || version.Kind != yaml.ScalarNode {
		p.add(version, "unsupported-version", fmt.Sprintf("this version of Harbour reads only files with \"version: %d\"", Format), "Update Harbour if "+what+" is newer.")
	}
}

func (p *parser) recipe(node *yaml.Node) *Recipe {
	fields := p.fields(node, "a recipe", recipeKeys)
	recipe := &Recipe{Version: Format, Limits: DefaultLimits}

	p.format(node, fields["version"], "the recipe")
	if name := fields["name"]; name != nil {
		recipe.Name = p.line(name, "the name")
	}
	images, axes := p.images(node, fields["image"], fields["tools"])
	recipe.Image, recipe.MoreImages = split(images)
	if limits := fields["limits"]; limits != nil {
		p.limits(limits, &recipe.Limits)
	}
	if history := fields["history"]; history != nil {
		recipe.History = p.yes(history, "\"history\"")
	}
	if node := fields["schedule"]; node != nil {
		if text := p.text(node, "the schedule"); text != "" {
			times, err := schedule.Parse(text)
			if err != nil {
				p.add(node, "wrong-schedule", err.Error(), "")
			} else {
				recipe.Schedule = times.String()
			}
		}
	}
	env := map[string]string{}
	if fields["env"] != nil {
		env = p.env(fields["env"], nil, &axes)
	}
	var network []Site
	if fields["network"] != nil {
		network = p.sites(fields["network"])
	}
	for _, a := range axes {
		if a.images == nil {
			p.listed = append(p.listed, a.key)
		}
	}
	if fields["parts"] != nil {
		p.known = p.parts(fields["parts"])
	}
	recipe.Steps = p.steps(node, fields["steps"], env, network)
	for _, name := range slices.Sorted(maps.Keys(p.known)) {
		if part := p.known[name]; !p.missed && !part.used && !part.broken {
			p.add(fields["parts"], "unused-part", fmt.Sprintf("no step uses the part %q", name), fmt.Sprintf("Add a step with \"use: %s\", or remove the part.", name))
		}
	}
	recipe.Versions = p.versions(images, axes, fields["exclude"])
	if len(recipe.Versions) > 0 {
		recipe.Image, recipe.MoreImages = "", nil
	}
	if node := fields["fail_fast"]; node != nil {
		recipe.FailFast = p.yes(node, "\"fail_fast\"")
		if len(axes) == 0 {
			p.add(node, "wrong-fail-fast", "\"fail_fast\" needs a list of values in \"tools\", \"image\" or \"env\"", "Example: python: [\"3.12\", \"3.13\"]")
		}
	}
	return recipe
}

// images finds the image, or one for each tool, and the lists among them.
func (p *parser) images(recipe, image, tools *yaml.Node) ([]string, []*axis) {
	switch {
	case image == nil && tools == nil:
		p.add(recipe, "missing-image", "the recipe names no tools and no image", "Add for example \"tools:\" with \"python: \\\"3.13\\\"\", or \"image: docker.io/library/debian:13\".")
	case image != nil && tools != nil:
		p.add(tools, "image-and-tools", "use either \"tools\" or \"image\"", "Remove one of them.")
	case image != nil && image.Kind == yaml.SequenceNode:
		a := p.list("image", image)
		a.images = []string{}
		for i, value := range a.values {
			a.images = append(a.images, p.called(image.Content[i], value))
		}
		return []string{""}, []*axis{a}
	case image != nil:
		if value := p.text(image, "the image"); value != "" {
			return []string{p.called(image, value)}, nil
		}
	default:
		return p.tools(tools)
	}
	return nil, nil
}

// tools finds the image of each tool, in the order of the recipe.
func (p *parser) tools(node *yaml.Node) (images []string, axes []*axis) {
	names := slices.Sorted(maps.Keys(toolImages))
	found := p.fields(node, "the tools", names)
	if len(found) == 0 && node.Kind == yaml.MappingNode && len(node.Content) == 0 {
		p.add(node, "missing-image", "\"tools\" is empty", "Name one of: "+strings.Join(names, ", ")+".")
	}
	system := ""
	if len(found) > 1 {
		system = p.system(node)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		name, value := node.Content[i].Value, node.Content[i+1]
		if found[name] != value {
			continue // A mistake, which has been reported.
		}
		if value.Kind == yaml.SequenceNode {
			a := p.list(name, value)
			a.images, a.place = []string{}, len(images)
			for i, version := range a.values {
				a.images = append(a.images, p.tool(value.Content[i], name, version, system))
			}
			images, axes = append(images, ""), append(axes, a)
		} else if version := p.text(value, "the version of "+name); version != "" {
			images = append(images, p.tool(value, name, version, system))
		}
	}
	return images, axes
}

// system chooses the Debian version for several tools. All of them share the
// libraries of one system, so their images must have the same one.
func (p *parser) system(tools *yaml.Node) string {
	system := ""
	for i := 1; i < len(tools.Content); i += 2 {
		values := []*yaml.Node{tools.Content[i]}
		if values[0].Kind == yaml.SequenceNode {
			values = values[0].Content
		}
		for _, value := range values {
			named, _, _ := strings.Cut(debianPattern.FindString(value.Value), "-")
			switch {
			case strings.Contains(value.Value, "alpine"):
				p.add(value, "different-systems", "several tools work together only in images with Debian, and this one has Alpine Linux", "Remove \"alpine\" from the version.")
			case named == "" || named == system:
			case system == "":
				system = named
			default:
				p.add(value, "different-systems", fmt.Sprintf("the tools name two versions of Debian, %s and %s", system, named), "Use the same one for all tools, or leave it out.")
			}
		}
	}
	return cmp.Or(system, debian)
}

func (p *parser) tool(node *yaml.Node, name, version, system string) string {
	if !versionPattern.MatchString(version) {
		p.add(node, "wrong-version", fmt.Sprintf("%q is not a version", version), "Example: \"3.13\"")
	}
	switch {
	case system == "" || debianPattern.MatchString(version):
	case version == "latest":
		version = system
	case name == "node" && (version == "slim" || strings.HasSuffix(version, "-slim")):
		version = strings.TrimSuffix(version, "slim") + system + "-slim"
	default:
		version += "-" + system
	}
	return toolImages[name] + ":" + version
}

// called reads the name of an image.
func (p *parser) called(node *yaml.Node, value string) string {
	if !imagePattern.MatchString(value) {
		p.add(node, "wrong-image", fmt.Sprintf("%q is not an image name", value), "Example: docker.io/library/debian:13")
		return ""
	}
	// The image is downloaded outside the virtual machine, so a recipe must not
	// send this computer to an address on its own network.
	if first, _, found := strings.Cut(value, "/"); found && isRegistry(first) {
		if _, err := ParseSite(first); err != nil {
			p.add(node, "wrong-image", fmt.Sprintf("%q is not a public image source", first), "Use a site name such as ghcr.io.")
			return ""
		}
	}
	return fullImage(value)
}

// fullImage adds the parts of an image name that Docker's tools leave out.
func fullImage(name string) string {
	first, _, found := strings.Cut(name, "/")
	if !found {
		return "docker.io/library/" + name
	}
	if !isRegistry(first) {
		return "docker.io/" + name
	}
	return name
}

// isRegistry tells a site from a folder in the first part of an image name.
func isRegistry(part string) bool {
	return strings.ContainsAny(part, ".:") || part == "localhost"
}

func (p *parser) limits(node *yaml.Node, limits *Limits) {
	fields := p.fields(node, "the limits", limitKeys)
	if n := fields["cpus"]; n != nil {
		value, err := strconv.Atoi(n.Value)
		if err != nil || value < 1 || value > 256 {
			p.add(n, "wrong-limit", fmt.Sprintf("%q is not a number of processors", n.Value), "Example: 4")
		} else {
			limits.CPUs = value
		}
	}
	if n := fields["memory"]; n != nil {
		limits.Memory = p.size(n, 128<<20)
	}
	if n := fields["disk"]; n != nil {
		limits.Disk = p.size(n, 256<<20)
	}
	if n := fields["time"]; n != nil {
		limits.Time = p.duration(n)
	}
}

func (p *parser) size(node *yaml.Node, least int64) int64 {
	match := sizePattern.FindStringSubmatch(node.Value)
	if node.Kind != yaml.ScalarNode || match == nil {
		p.add(node, "wrong-size", fmt.Sprintf("%q is not a size", node.Value), "Use whole numbers with MB or GB, such as 512MB or 4GB.")
		return 0
	}
	value, _ := strconv.ParseInt(match[1], 10, 64)
	value <<= 20
	if match[2] == "GB" {
		value <<= 10
	}
	if value < least {
		p.add(node, "wrong-size", fmt.Sprintf("%s is too small", node.Value), fmt.Sprintf("Use at least %dMB.", least>>20))
	}
	return value
}

func (p *parser) duration(node *yaml.Node) time.Duration {
	value, err := time.ParseDuration(node.Value)
	if node.Kind != yaml.ScalarNode || err != nil || value < time.Second || value > 24*time.Hour {
		p.add(node, "wrong-time", fmt.Sprintf("%q is not a time between 1s and 24h", node.Value), "Examples: 90s, 20m, 1h30m")
		return 0
	}
	return value
}

func (p *parser) steps(recipe, node *yaml.Node, env map[string]string, network []Site) []Step {
	if node == nil {
		p.add(recipe, "missing-steps", "the recipe has no steps", "Add \"steps:\" with at least one \"- run: command\".")
		return nil
	}
	if node.Kind != yaml.SequenceNode || len(node.Content) == 0 {
		p.add(node, "missing-steps", "\"steps\" must be a list with at least one step", "Start each step with \"- name: ...\".")
		return nil
	}
	if len(node.Content) > maxSteps {
		p.add(node, "too-many-steps", fmt.Sprintf("a recipe can have %d steps", maxSteps), "Join some of them.")
		return nil
	}
	keys := append(slices.Clone(stepKeys), "use", "with")
	steps := make([]Step, 0, len(node.Content))
	entries := make([]entry, 0, len(node.Content))
	names, unique := map[string]bool{}, true
	claim := func(name string, at *yaml.Node) {
		if names[name] {
			p.add(at, "repeated-name", fmt.Sprintf("two steps are named %q", name), "Give each step its own name.")
			unique = false
		}
		names[name] = true
	}
	for i, item := range node.Content {
		fields := p.fields(item, "a step", keys)
		e := entry{name: fmt.Sprintf("Step %d", i+1), node: item, keys: fields, from: len(steps)}
		at := item
		if n := fields["name"]; n != nil {
			at = n
			if name := p.line(n, "the name"); name != "" {
				e.name = name
			}
		}
		claim(e.name, at)
		if fields["use"] != nil && p.known == nil {
			p.add(fields["use"], "nested-part", "a part cannot use another part", "Write the steps here, or use both parts in the recipe.")
		} else if fields["use"] != nil {
			added := p.use(item, fields, e.name, env, network)
			for _, step := range added {
				claim(step.Name, at)
			}
			steps = append(steps, added...)
		} else {
			steps = append(steps, p.step(item, fields, e.name, env, network))
		}
		if len(steps) > maxSteps {
			p.add(item, "too-many-steps", fmt.Sprintf("a recipe can have %d steps, with those of its parts", maxSteps), "Join some of them.")
			return nil
		}
		e.to, e.requests, p.requests = len(steps), p.requests, nil
		entries = append(entries, e)
	}
	if p.needs(steps, entries) && unique {
		p.connect(steps, entries)
		p.apart(steps, entries)
	}
	return steps
}

// entry is an item in the list of steps. It stands for one step, or for all
// steps of a part.
type entry struct {
	name     string
	node     *yaml.Node
	keys     map[string]*yaml.Node
	from, to int // Its steps.
	requests []request
}

func (e *entry) isPart() bool { return e.keys["use"] != nil }

func (p *parser) step(item *yaml.Node, fields map[string]*yaml.Node, name string, env map[string]string, network []Site) Step {
	step := Step{Name: name, Dir: ".", Env: env, Network: network}
	if n := fields["with"]; n != nil {
		p.add(n, "with-alone", "\"with\" gives a part its inputs, and this step has no \"use\"", "Use \"env\" for the variables of a command.")
	}
	if n := fields["run"]; n != nil {
		step.Run = p.text(n, "\"run\"")
	} else if item.Kind == yaml.MappingNode {
		p.add(item, "missing-run", fmt.Sprintf("%q has no command", step.Name), "Add \"run: command\".")
	}
	if n := fields["dir"]; n != nil {
		step.Dir = p.dir(n)
	}
	if n := fields["env"]; n != nil {
		step.Env = p.env(n, env, nil)
	}
	if n := fields["network"]; n != nil {
		step.Network = p.sites(n)
	}
	if n := fields["root"]; n != nil {
		step.Root = p.yes(n, "\"root\"")
	}
	if n := fields["time"]; n != nil {
		step.Time = p.duration(n)
	}
	if n := fields["keep"]; n != nil {
		step.Keep = p.files(n, step.Dir)
	}
	if n := fields["reports"]; n != nil {
		step.Reports = p.files(n, step.Dir)
	}
	if n := fields["if"]; n != nil {
		step.If = p.condition(n)
	}
	if n := fields["outputs"]; n != nil {
		step.Outputs = p.outputs(n)
	}
	return step
}

// needs fills in what each step waits for. Without the key, a step waits for
// every step above it. A part is named as a whole: whoever needs it waits for
// all its steps, and its own first steps wait for what it needs.
func (p *parser) needs(steps []Step, entries []entry) (ok bool) {
	ok = true
	for i, e := range entries {
		var waits []string
		if node := e.keys["needs"]; node == nil {
			waits = ends(steps[:e.from])
		} else {
			var fine bool
			waits, fine = p.named(node, steps, entries, i)
			ok = ok && fine
		}
		for at := e.from; at < e.to; at++ {
			if len(steps[at].Needs) == 0 {
				steps[at].Needs, steps[at].Named = slices.Clone(waits), e.keys["needs"] != nil
			}
		}
		if len(p.problems) == maxProblems {
			return false // No other one would be shown.
		}
	}
	return ok
}

// named finds the steps behind the names in one "needs".
func (p *parser) named(node *yaml.Node, steps []Step, entries []entry, i int) (waits []string, ok bool) {
	waits, ok = []string{}, true
	if node.Kind != yaml.SequenceNode || len(node.Content) > maxSteps {
		p.add(node, "wrong-type", "\"needs\" must be a list with the names of steps", "Example: [Install, Build]. An empty list lets the step start at once.")
		return waits, false
	}
	self := entries[i].name
	for _, item := range node.Content {
		if len(p.problems) == maxProblems {
			return waits, false
		}
		name := p.line(item, "the name")
		called := func(other entry) bool { return other.name == name }
		if at := slices.IndexFunc(entries[:i], called); at >= 0 {
			for _, step := range ends(steps[entries[at].from:entries[at].to]) {
				if !slices.Contains(waits, step) {
					waits = append(waits, step)
				}
			}
			continue
		}
		ok = false
		var message, fix string
		switch {
		case name == "":
			continue
		case name == self:
			message, fix = "%q needs %q, which is the step itself", "Remove it."
		case slices.ContainsFunc(entries[i:], called):
			message, fix = "%q needs %q, which comes later", fmt.Sprintf("Move %q above %q.", name, self)
		default:
			message, fix = "%q needs %q, which is not a step", "Use the name of a step above it."
			all := make([]string, i)
			for at := range all {
				all[at] = entries[at].name
			}
			if near := closest(name, all); near != "" {
				fix = fmt.Sprintf("Did you mean %q?", near)
			}
		}
		p.add(item, "wrong-need", fmt.Sprintf(message, self, name), fix)
	}
	return waits, ok
}

// apart refuses steps that can run at the same time and would get in each
// other's way.
func (p *parser) apart(steps []Step, entries []entry) {
	together := Together(order(steps))
	owner := make([]*entry, len(steps))
	for i := range entries {
		for at := entries[i].from; at < entries[i].to; at++ {
			owner[at] = &entries[i]
		}
	}
	at := func(i int, key string) *yaml.Node {
		if node := owner[i].keys[key]; node != nil {
			return node
		}
		return owner[i].node
	}
	// The steps of one part were compared when the part was read.
	overlap := func(i, j int) bool { return together[i][j] && owner[i] != owner[j] }
	for j, step := range steps {
		// The steps share one machine, so one could use the connections of the
		// other. With the same sites, there is nothing to gain from that.
		for i, other := range steps[:j] {
			if overlap(i, j) && !sameSites(step.Network, other.Network) {
				fix := fmt.Sprintf("add %q to the \"needs\" of %q.", owner[i].name, owner[j].name)
				if owner[i].isPart() || owner[j].isPart() {
					fix = "A" + fix[1:]
				} else {
					fix = "Give both the same \"network\", or " + fix
				}
				p.add(at(j, "network"), "different-networks",
					fmt.Sprintf("%q and %q can run at the same time, so they must name the same sites", other.Name, step.Name), fix)
				break
			}
		}
		// A step removes old reports when it starts.
		for i, other := range steps[:j] {
			if report := sameFile(step.Reports, other.Reports); overlap(i, j) && report != "" {
				p.add(at(j, "reports"), "same-report",
					fmt.Sprintf("%q and %q can run at the same time and both write the report %s", other.Name, step.Name, report),
					"Give each step a report with its own name.")
				break
			}
		}
	}
}

func sameSites(a, b []Site) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(site Site) bool { return !slices.Contains(b, site) })
}

// sameFile finds a pattern that covers one of the other list. Two patterns that
// have only some files in common are not found.
func sameFile(a, b []string) string {
	for _, one := range a {
		for _, two := range b {
			if one == two || pick.Match(one, two) || pick.Match(two, one) {
				return one
			}
		}
	}
	return ""
}

// condition reads "if". Its files count from the root folder of the project,
// because a step can depend on files outside its own folder.
func (p *parser) condition(node *yaml.Node) *Condition {
	fields := p.fields(node, "\"if\"", ifKeys)
	if node.Kind == yaml.MappingNode && len(node.Content) == 0 {
		p.add(node, "wrong-type", "\"if\" is empty", "Example: changed: [src, tests]")
	}
	condition := &Condition{}
	if n := fields["changed"]; n != nil {
		condition.Changed = p.files(n, ".")
	}
	if n := fields["branch"]; n != nil {
		condition.Branch = p.files(n, ".")
	}
	return condition
}

func (p *parser) yes(node *yaml.Node, what string) bool {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!bool" {
		p.add(node, "wrong-type", what+" must be true or false", "")
	}
	return strings.EqualFold(node.Value, "true")
}

// files reads patterns, which start in the folder of their step.
func (p *parser) files(node *yaml.Node, dir string) []string {
	if node.Kind != yaml.SequenceNode || len(node.Content) == 0 || len(node.Content) > maxFiles {
		p.add(node, "wrong-type", fmt.Sprintf("this must be a list of 1 to %d files or folders", maxFiles), "Example: [dist/*.whl, coverage]")
		return nil
	}
	patterns := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		value := p.line(item, "the file")
		if value == "" {
			continue
		}
		if err := pick.Check(value); err != nil {
			p.add(item, "wrong-file", fmt.Sprintf("%q cannot be used here: %v", value, err), "Use a path inside the project, such as dist/*.whl or **/junit.xml.")
			continue
		}
		patterns = append(patterns, path.Join(dir, value))
	}
	return patterns
}

func (p *parser) dir(node *yaml.Node) string {
	value := p.line(node, "the folder")
	if value == "" {
		return "."
	}
	if !inside(value) {
		p.add(node, "wrong-folder", fmt.Sprintf("%q is not a folder inside the project", value), "Use a path such as packages/web, with forward slashes.")
		return "."
	}
	return path.Clean(value)
}

// inside reports whether a path stays in the project. It does not look for links.
func inside(value string) bool {
	clean := path.Clean(value)
	return !path.IsAbs(value) && clean != ".." && !strings.HasPrefix(clean, "../") && !strings.Contains(value, `\`)
}

// env reads variables. Only those of the whole recipe can have a list of values.
func (p *parser) env(node *yaml.Node, base map[string]string, axes *[]*axis) map[string]string {
	env := make(map[string]string, len(base))
	for name, value := range base {
		env[name] = value
	}
	if node.Kind != yaml.MappingNode {
		p.add(node, "wrong-type", "\"env\" must be a list of \"NAME: value\" lines", "")
		return env
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		switch {
		case !envPattern.MatchString(key.Value):
			p.add(key, "wrong-variable", fmt.Sprintf("%q is not a variable name", key.Value), "Use letters, digits and underscores.")
			continue
		case seen[key.Value]:
			p.add(key, "repeated-key", fmt.Sprintf("%q appears twice in \"env\"", key.Value), "Keep one of them.")
			continue
		case value.Kind == yaml.SequenceNode && axes == nil:
			p.add(value, "wrong-type", fmt.Sprintf("the value of %s must be text", key.Value), "Move the list to the \"env\" of the recipe, which runs all steps once for each value.")
			continue
		case value.Kind == yaml.SequenceNode:
			seen[key.Value] = true
			if slices.ContainsFunc(*axes, func(a *axis) bool { return a.key == key.Value }) {
				p.add(key, "repeated-key", fmt.Sprintf("%q is also the name of another list", key.Value), "Choose another name for the variable.")
				continue
			}
			*axes = append(*axes, p.list(key.Value, value))
			continue
		case value.Kind == yaml.MappingNode && axes == nil:
			seen[key.Value] = true
			delete(env, key.Value) // The value of the recipe does not count here.
			p.request(key.Value, value, nil)
			continue
		case value.Kind != yaml.ScalarNode:
			p.add(value, "wrong-type", fmt.Sprintf("the value of %s must be text", key.Value), "")
			continue
		case strings.ContainsRune(value.Value, 0):
			p.add(value, "wrong-type", fmt.Sprintf("the value of %s contains a zero byte", key.Value), "")
			continue
		}
		seen[key.Value] = true
		if value.Tag == "!!null" {
			env[key.Value] = ""
		} else {
			env[key.Value] = value.Value
		}
	}
	return env
}

func (p *parser) sites(node *yaml.Node) []Site {
	if node.Kind != yaml.SequenceNode {
		p.add(node, "wrong-type", "\"network\" must be a list of sites", "Example: [pypi.org, files.pythonhosted.org]")
		return nil
	}
	if len(node.Content) > maxSites {
		p.add(node, "too-many-sites", fmt.Sprintf("a step can name %d sites", maxSites), "")
		return nil
	}
	sites := make([]Site, 0, len(node.Content))
	for _, item := range node.Content {
		site, err := ParseSite(item.Value)
		if item.Kind != yaml.ScalarNode || err != nil {
			p.add(item, "wrong-site", fmt.Sprintf("%q is not a site", item.Value), "Use a name such as pypi.org, *.example.org or example.org:8443, without https://.")
			continue
		}
		if !slices.Contains(sites, site) {
			sites = append(sites, site)
		}
	}
	return sites
}

// ParseSite reads a site such as "pypi.org" or "example.org:8443". Addresses
// made of numbers are refused, because they hide who is being contacted.
func ParseSite(text string) (Site, error) {
	host, portText, hasPort := strings.Cut(strings.ToLower(text), ":")
	site := Site{Host: host}
	if hasPort {
		port, err := strconv.Atoi(portText)
		if err != nil || port < 1 || port > 65535 {
			return Site{}, fmt.Errorf("%q has no valid port", text)
		}
		site.Port = port
	}
	if len(host) > 253 || !hostPattern.MatchString(host) {
		return Site{}, fmt.Errorf("%q is not a site name", text)
	}
	if strings.HasPrefix(host, "*.") && strings.Count(host, ".") < 2 {
		return Site{}, fmt.Errorf("%q covers too much", text)
	}
	return site, nil
}

// text reads a value that must not be empty.
func (p *parser) text(node *yaml.Node, what string) string {
	if node.Kind != yaml.ScalarNode {
		p.add(node, "wrong-type", what+" must be text", "")
		return ""
	}
	if node.Tag == "!!float" && node.Style == 0 {
		p.add(node, "unquoted-number", fmt.Sprintf("%s must be in quotes, because YAML reads %s as a number", what, node.Value), fmt.Sprintf("Write \"%s\".", node.Value))
		return ""
	}
	if strings.TrimSpace(node.Value) == "" || node.Tag == "!!null" || strings.ContainsRune(node.Value, 0) {
		p.add(node, "missing-value", what+" is empty", "")
		return ""
	}
	return node.Value
}

// line reads a short value that is shown to people.
func (p *parser) line(node *yaml.Node, what string) string {
	value := p.text(node, what)
	if len(value) > 100 || strings.ContainsFunc(value, func(r rune) bool {
		return r < ' ' || r == 0x7f || r >= 0x80 && r < 0xa0 || r == 0xfffd || isDirection(r)
	}) {
		p.add(node, "wrong-name", what+" must be one line of at most 100 bytes without control characters", "")
		return ""
	}
	return value
}

// isDirection reports characters that reorder the text around them.
func isDirection(r rune) bool {
	return r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 || r == 0x200e || r == 0x200f
}

// closest returns the allowed name that differs by at most two letters.
func closest(name string, allowed []string) string {
	best, distance := "", 3
	if len(name) > 40 {
		return ""
	}
	for _, candidate := range allowed {
		if max(len(name)-len(candidate), len(candidate)-len(name)) >= distance {
			continue // The lengths alone differ too much.
		}
		if d := difference(name, candidate); d < distance && d < len(candidate) {
			best, distance = candidate, d
		}
	}
	return best
}

// difference counts the letters to add, remove or change between two words.
func difference(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diagonal := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := diagonal
			if a[i-1] != b[j-1] {
				cost++
			}
			diagonal = row[j]
			row[j] = min(row[j]+1, row[j-1]+1, cost)
		}
	}
	return row[len(b)]
}
