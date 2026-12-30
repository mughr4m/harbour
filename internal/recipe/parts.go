// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	maxParts  = 20
	maxInputs = 50
	maxInput  = 4096 // Bytes of one value.
)

var (
	partKeys  = []string{"version", "name", "inputs", "steps"}
	inputKeys = []string{"about", "type", "default", "options"}
	useKeys   = []string{"name", "use", "with", "needs", "dir", "network", "root"}

	partPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,49}$`)
	numberPattern = regexp.MustCompile(`^-?[0-9]{1,15}$`)
)

// Reader returns the content of a file in the project, by its path with forward
// slashes. It must refuse everything outside the project.
type Reader func(name string) ([]byte, error)

// part is a file with steps that a recipe can use.
type part struct {
	file   string
	inputs []input
	steps  []Step // With only their own variables, and names without a prefix.
	used   bool
	broken bool // Its mistakes are listed already.
}

// input is a value that a part asks for. Commands get it as a variable. It is
// never put into the text of a command.
type input struct {
	name     string
	kind     string
	value    string // The default.
	required bool
	options  []string
}

// parts reads the files that the recipe names.
func (p *parser) parts(node *yaml.Node) map[string]*part {
	found := map[string]*part{}
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		p.add(node, "wrong-type", "\"parts\" must be a list of \"name: file\" lines", "Example: checks: ci/checks.yml")
		return found
	}
	if len(node.Content)/2 > maxParts {
		p.add(node, "too-many-parts", fmt.Sprintf("a recipe can have %d parts", maxParts), "")
		return found
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		switch {
		case !partPattern.MatchString(key.Value):
			p.add(key, "wrong-name", fmt.Sprintf("%q cannot be the name of a part", key.Value), "Use up to 50 letters, digits, \"-\" and \"_\".")
		case found[key.Value] != nil:
			p.add(key, "repeated-key", fmt.Sprintf("%q appears twice in \"parts\"", key.Value), "Keep one of them.")
		default:
			found[key.Value] = p.part(value)
		}
	}
	return found
}

func (p *parser) part(node *yaml.Node) *part {
	found := &part{broken: true}
	name := p.line(node, "the file of a part")
	if name == "" {
		return found
	}
	clean := path.Clean(name)
	if !inside(name) || path.Ext(clean) != ".yml" && path.Ext(clean) != ".yaml" {
		p.add(node, "wrong-part", fmt.Sprintf("%q is not a YAML file inside the project", name), "Use a path such as ci/checks.yml, with forward slashes.")
		return found
	}
	found.file = clean
	if p.read == nil {
		p.add(node, "wrong-part", "parts cannot be read here", "")
		return found
	}
	data, err := p.read(clean)
	if err != nil {
		message, fix := fmt.Sprintf("the part %s cannot be read: %v", clean, err), ""
		if errors.Is(err, fs.ErrNotExist) {
			message, fix = fmt.Sprintf("the project has no file %s", clean), "The path starts in the folder of the recipe."
		}
		p.add(node, "wrong-part", message, fix)
		return found
	}
	own := &parser{file: clean}
	if document := own.document(data, "the part"); document != nil {
		own.content(document, found)
	}
	for _, problem := range own.problems {
		if len(p.problems) < maxProblems {
			p.problems = append(p.problems, problem)
		}
	}
	found.broken = len(own.problems) > 0
	return found
}

// content reads the file of a part. It has steps and inputs, and nothing that
// decides about the machine or the run.
func (p *parser) content(node *yaml.Node, found *part) {
	fields := p.fields(node, "a part", partKeys)
	p.format(node, fields["version"], "the part")
	if name := fields["name"]; name != nil {
		p.line(name, "the name")
	}
	if inputs := fields["inputs"]; inputs != nil {
		found.inputs = p.inputs(inputs)
	}
	found.steps = p.steps(node, fields["steps"], nil, nil)
	for i, step := range found.steps {
		for _, in := range found.inputs {
			if _, hidden := step.Env[in.name]; hidden {
				p.add(fields["steps"].Content[i], "hidden-input", fmt.Sprintf("%q sets the variable %s, which is also an input", step.Name, in.name), "Give one of them another name.")
			}
		}
	}
}

func (p *parser) inputs(node *yaml.Node) []input {
	if node.Kind != yaml.MappingNode || len(node.Content)/2 > maxInputs {
		p.add(node, "wrong-type", fmt.Sprintf("\"inputs\" must be a list of at most %d inputs, each with its own lines", maxInputs), "Example: \"SCRIPT: {default: test}\"")
		return nil
	}
	var inputs []input
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		switch {
		case !envPattern.MatchString(key.Value):
			p.add(key, "wrong-variable", fmt.Sprintf("%q cannot be the name of an input", key.Value), "Commands get an input as a variable, so use letters, digits and underscores.")
		case slices.ContainsFunc(inputs, func(in input) bool { return in.name == key.Value }):
			p.add(key, "repeated-key", fmt.Sprintf("%q appears twice in \"inputs\"", key.Value), "Keep one of them.")
		default:
			inputs = append(inputs, p.input(key.Value, value))
		}
	}
	return inputs
}

func (p *parser) input(name string, node *yaml.Node) input {
	in := input{name: name, kind: "text", required: true}
	if node.Tag == "!!null" {
		return in // Only the name: a text that must be given.
	}
	fields := p.fields(node, "an input", inputKeys)
	if n := fields["about"]; n != nil {
		p.text(n, "\"about\"")
	}
	if n := fields["type"]; n != nil {
		if in.kind = n.Value; n.Kind != yaml.ScalarNode || !slices.Contains([]string{"text", "number", "bool"}, in.kind) {
			p.add(n, "wrong-type", fmt.Sprintf("%q is not a type of input", n.Value), "Use text, number or bool.")
			in.kind = "text"
		}
	}
	if n := fields["options"]; n != nil {
		if n.Kind != yaml.SequenceNode || len(n.Content) == 0 || len(n.Content) > maxInputs {
			p.add(n, "wrong-type", fmt.Sprintf("\"options\" must be a list of 1 to %d values", maxInputs), "Example: [test, lint]")
		} else {
			var options []string // Not yet in the input, which would compare them with each other.
			for _, item := range n.Content {
				if value, ok := p.value(item, in); ok {
					options = append(options, value)
				}
			}
			in.options = options
		}
	}
	if n := fields["default"]; n != nil {
		in.value, _ = p.value(n, in)
		in.required = false
	}
	return in
}

// value reads a value for an input, as the variable will have it.
func (p *parser) value(node *yaml.Node, in input) (string, bool) {
	value := node.Value
	if node.Tag == "!!null" {
		value = ""
	}
	switch {
	case node.Kind != yaml.ScalarNode:
		p.add(node, "wrong-input", fmt.Sprintf("the value of %s must be one value", in.name), "")
	case len(value) > maxInput || strings.ContainsRune(value, 0):
		p.add(node, "wrong-input", fmt.Sprintf("the value of %s can have %d bytes and no zero byte", in.name, maxInput), "")
	case in.kind == "number" && !numberPattern.MatchString(value):
		p.add(node, "wrong-input", fmt.Sprintf("%s must be a whole number, and %q is not", in.name, value), "")
	case in.kind == "bool" && !strings.EqualFold(value, "true") && !strings.EqualFold(value, "false"):
		p.add(node, "wrong-input", fmt.Sprintf("%s must be true or false, and %q is not", in.name, value), "")
	default:
		if in.kind == "bool" {
			value = strings.ToLower(value)
		}
		if len(in.options) > 0 && !slices.Contains(in.options, value) {
			p.add(node, "wrong-input", fmt.Sprintf("%q is not possible for %s", value, in.name), "Use one of: "+strings.Join(in.options, ", ")+".")
			return "", false
		}
		return value, true
	}
	return "", false
}

// use turns a step with "use" into the steps of the part.
func (p *parser) use(item *yaml.Node, fields map[string]*yaml.Node, name string, env map[string]string, network []Site) []Step {
	for i := 0; i < len(item.Content); i += 2 {
		if key := item.Content[i]; slices.Contains(stepKeys, key.Value) && !slices.Contains(useKeys, key.Value) {
			fix := "It belongs to a step inside the part."
			if key.Value == "env" {
				fix = "Give the part its inputs with \"with\"."
			}
			p.add(key, "use-and-more", fmt.Sprintf("a step with \"use\" cannot have %q", key.Value), fix)
		}
	}
	wanted := p.line(fields["use"], "the name of the part")
	if wanted == "" {
		return nil
	}
	found := p.known[wanted]
	if found == nil {
		p.missed = true
		fix := "Name it at the top of the recipe. Example: \"parts: {" + wanted + ": ci/checks.yml}\""
		if near := closest(wanted, slices.Sorted(maps.Keys(p.known))); near != "" {
			fix = fmt.Sprintf("Did you mean %q?", near)
		}
		p.add(fields["use"], "unknown-part", fmt.Sprintf("the recipe has no part %q", wanted), fix)
		return nil
	}
	found.used = true
	if found.broken {
		return nil
	}

	p.unlisted(fields["use"], wanted, found)
	values := p.with(fields["use"], fields["with"], wanted, found)
	dir := "."
	if n := fields["dir"]; n != nil {
		dir = p.dir(n)
	}
	if n := fields["network"]; n != nil {
		network = p.sites(n)
	}
	root := fields["root"] != nil && p.yes(fields["root"], "\"root\"")
	p.granted(fields["use"], name, found, network, root)

	steps := slices.Clone(found.steps)
	for i := range steps {
		step := &steps[i]
		step.Part = found.file
		step.Name = name + ": " + step.Name
		step.Dir = path.Join(dir, step.Dir)
		step.Keep, step.Reports = below(dir, step.Keep), below(dir, step.Reports)
		own := step.Env
		step.Env = make(map[string]string, len(env)+len(values)+len(own))
		maps.Copy(step.Env, env)
		maps.Copy(step.Env, values)
		maps.Copy(step.Env, own)
		needs := make([]string, len(step.Needs))
		for at, need := range step.Needs {
			needs[at] = name + ": " + need
		}
		step.Needs = needs
	}
	return steps
}

func below(dir string, patterns []string) []string {
	var moved []string
	for _, pattern := range patterns {
		moved = append(moved, path.Join(dir, pattern))
	}
	return moved
}

// unlisted refuses a part that sets a variable with a list of values. It would
// replace them, and every version would test the same.
func (p *parser) unlisted(use *yaml.Node, name string, found *part) {
	for _, listed := range p.listed {
		sets := slices.ContainsFunc(found.inputs, func(in input) bool { return in.name == listed }) ||
			slices.ContainsFunc(found.steps, func(step Step) bool { _, ok := step.Env[listed]; return ok })
		if sets {
			p.add(use, "hidden-list", fmt.Sprintf("the recipe has a list of values for %s, and the part %q sets that variable itself", listed, name), "Give the variable in the recipe another name.")
		}
	}
}

// with finds a value for every input of a part.
func (p *parser) with(use, node *yaml.Node, name string, found *part) map[string]string {
	names := make([]string, len(found.inputs))
	for i, in := range found.inputs {
		names[i] = in.name
	}
	given := map[string]*yaml.Node{}
	switch {
	case node == nil:
	case len(names) == 0:
		p.add(node, "wrong-input", fmt.Sprintf("the part %q has no inputs", name), "Remove \"with\".")
	default:
		given = p.fields(node, "the inputs of "+strconv.Quote(name), names)
	}
	values := make(map[string]string, len(names))
	for _, in := range found.inputs {
		switch value := given[in.name]; {
		case slices.Contains(p.listed, in.name): // Refused already.
		case value != nil:
			values[in.name], _ = p.value(value, in)
		case in.required:
			p.add(use, "missing-input", fmt.Sprintf("the part %q needs a value for %s", name, in.name), fmt.Sprintf("Add \"with: {%s: value}\" to this step.", in.name))
		default:
			values[in.name] = in.value
		}
	}
	return values
}

// granted checks that the recipe allows what the part needs. The part only asks,
// so whoever reads the recipe sees every site, also when the part changes.
func (p *parser) granted(use *yaml.Node, name string, found *part, network []Site, root bool) {
	var missing []string
	all := make([]string, 0, len(network))
	for _, site := range network {
		all = append(all, quoted(site))
	}
	asksRoot := false
	for _, step := range found.steps {
		asksRoot = asksRoot || step.Root
		for _, site := range step.Network {
			if text := quoted(site); !slices.Contains(missing, text) && !slices.ContainsFunc(network, func(allowed Site) bool { return allowed.covers(site) }) {
				missing = append(missing, text)
			}
		}
	}
	if len(missing) > 0 {
		p.add(use, "missing-site", fmt.Sprintf("%q uses %s, which needs sites that the recipe does not allow: %s", name, found.file, strings.Join(missing, ", ")),
			fmt.Sprintf("If you agree, write in this step: \"network: [%s]\"", strings.Join(append(all, missing...), ", ")))
	}
	if asksRoot && !root {
		p.add(use, "missing-root", fmt.Sprintf("%q uses %s, which has a step that runs as the administrator of the machine", name, found.file),
			"If you agree, write in this step: \"root: true\"")
	}
}

// quoted writes a site as a recipe needs it.
func quoted(site Site) string {
	if text := site.String(); strings.HasPrefix(text, "*") {
		return strconv.Quote(text)
	}
	return site.String()
}

// covers reports whether a site includes everything that another one allows.
func (s Site) covers(other Site) bool {
	if s.Port != other.Port && (s.Port != 0 || other.Port != 80 && other.Port != 443) {
		return false
	}
	if below, ok := strings.CutPrefix(s.Host, "*"); ok {
		return len(other.Host) > len(below) && strings.HasSuffix(other.Host, below)
	}
	return s.Host == other.Host
}
