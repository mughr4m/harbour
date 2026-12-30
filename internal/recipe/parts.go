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
	maxParts   = 20
	maxInputs  = 50
	maxInput   = 4096 // Bytes of one value.
	maxAddress = 300
)

var (
	partKeys   = []string{"version", "name", "inputs", "steps"}
	inputKeys  = []string{"about", "type", "default", "options"}
	originKeys = []string{"git", "commit", "file"}
	useKeys    = []string{"name", "use", "with", "needs", "dir", "network", "root"}

	repositoryPattern = regexp.MustCompile(`^https://([^/@:]+)/([A-Za-z0-9._~-]+(?:/[A-Za-z0-9._~-]+)*)$`)
	commitPattern     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	partPattern       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,49}$`)
	numberPattern     = regexp.MustCompile(`^-?[0-9]{1,15}$`)
)

// Reader finds the files of parts. It never uses the network.
type Reader interface {
	// File returns a file of the project, by its path with forward slashes. It
	// must refuse everything outside the project.
	File(name string) ([]byte, error)
	// Stored returns a file from a Git repository that was downloaded before. It
	// returns ErrNotStored for any other.
	Stored(origin Origin) ([]byte, error)
}

// ErrNotStored means that a file has to be downloaded first.
var ErrNotStored = errors.New("the file was not downloaded yet")

// Origin is a file in a public Git repository, at one commit. The number of a
// commit is a checksum of its content, so the file can never change.
type Origin struct {
	Repository string `json:"git"`
	Commit     string `json:"commit"`
	File       string `json:"file"`
}

func (o Origin) String() string { return o.Repository + "@" + o.Commit + ":" + o.File }

// Host is the site of the repository.
func (o Origin) Host() string {
	host, _, _ := strings.Cut(strings.TrimPrefix(o.Repository, "https://"), "/")
	return host
}

// short is for messages.
func (o Origin) short() string {
	return strings.TrimPrefix(o.Repository, "https://") + "@" + o.Commit[:12] + ":" + o.File
}

// part is a file with steps that a recipe can use.
type part struct {
	file   string // As messages name it.
	from   string // As the plan names it.
	origin *Origin
	inputs []Input
	steps  []Step // With only their own variables, and names without a prefix.
	used   bool
	broken bool // Its mistakes are listed already.
}

// Input is a value that a part asks for. Commands get it as a variable. It is
// never put into the text of a command.
type Input struct {
	Name     string   `json:"name"`
	About    string   `json:"about,omitempty"`
	Type     string   `json:"type"`
	Default  string   `json:"default"`
	Required bool     `json:"required"`
	Options  []string `json:"options,omitempty"`
}

// Part is what a part asks of the recipe that uses it.
type Part struct {
	Name    string   `json:"name"`
	File    string   `json:"file,omitempty"`   // In the project.
	Origin  *Origin  `json:"origin,omitempty"` // In a Git repository.
	Inputs  []Input  `json:"inputs"`
	Outputs []Output `json:"outputs"`
	Network []string `json:"network"`
	Root    bool     `json:"root"`
	Steps   []Step   `json:"steps"`
}

// Parts reads only the parts that a recipe names. They can be shown before a
// step uses them.
func Parts(data []byte, read Reader) ([]Part, error) {
	p := &parser{read: read}
	document := p.document(data, "the recipe")
	var known map[string]*part
	if document != nil {
		if node := p.fields(document, "a recipe", recipeKeys)["parts"]; node != nil {
			known = p.parts(node)
		}
	}
	if len(p.problems) > 0 {
		return nil, p.sorted()
	}
	parts := make([]Part, 0, len(known))
	for _, name := range slices.Sorted(maps.Keys(known)) {
		found := known[name]
		part := Part{Name: name, Origin: found.origin, Inputs: found.inputs, Network: []string{}, Outputs: []Output{}, Steps: found.steps}
		if part.Inputs == nil {
			part.Inputs = []Input{}
		}
		if found.origin == nil {
			part.File = found.file
		}
		for _, step := range found.steps {
			part.Root = part.Root || step.Root
			part.Outputs = append(part.Outputs, step.Outputs...)
			for _, site := range step.Network {
				if text := site.String(); !slices.Contains(part.Network, text) {
					part.Network = append(part.Network, text)
				}
			}
		}
		parts = append(parts, part)
	}
	return parts, nil
}

// parts reads the files that the recipe names.
func (p *parser) parts(node *yaml.Node) map[string]*part {
	found := map[string]*part{}
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		p.add(node, "wrong-type", "\"parts\" must give each part a name", "Example: \"checks: ci/checks.yml\"")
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
	if p.read == nil {
		p.add(node, "wrong-part", "parts cannot be read here", "")
		return found
	}
	var data []byte
	var err error
	if node.Kind == yaml.MappingNode {
		if found.origin = p.origin(node); found.origin == nil {
			return found
		}
		found.file, found.from = found.origin.short(), found.origin.String()
		data, err = p.read.Stored(*found.origin)
	} else {
		if found.file = p.partFile(node); found.file == "" {
			return found
		}
		found.from = found.file
		data, err = p.read.File(found.file)
	}
	switch {
	case errors.Is(err, ErrNotStored):
		p.add(node, "missing-download", fmt.Sprintf("the part %s is not on this computer yet", found.file), "To download it and see what it needs: harbour parts")
		p.missing = append(p.missing, *found.origin)
		return found
	case errors.Is(err, fs.ErrNotExist):
		p.add(node, "wrong-part", fmt.Sprintf("the project has no file %s", found.file), "The path starts in the folder of the recipe.")
		return found
	case err != nil:
		p.add(node, "wrong-part", fmt.Sprintf("the part %s cannot be read: %v", found.file, err), "")
		return found
	}
	own := &parser{file: found.file}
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

// partFile reads the path of a part.
func (p *parser) partFile(node *yaml.Node) string {
	name := p.line(node, "the file of a part")
	if name == "" {
		return ""
	}
	clean := path.Clean(name)
	if !inside(name) || path.Ext(clean) != ".yml" && path.Ext(clean) != ".yaml" {
		p.add(node, "wrong-part", fmt.Sprintf("%q is not a YAML file inside the project", name), "Use a path such as ci/checks.yml, with forward slashes.")
		return ""
	}
	return clean
}

// origin reads where a part in a Git repository is.
func (p *parser) origin(node *yaml.Node) *Origin {
	before := len(p.problems)
	fields := p.fields(node, "a part", originKeys)
	for _, key := range originKeys {
		if fields[key] == nil && len(p.problems) == before {
			p.add(node, "wrong-part", fmt.Sprintf("the part has no %q", key), "A part from a Git repository needs \"git\", \"commit\" and \"file\".")
		}
	}
	if len(p.problems) > before {
		return nil
	}
	var o Origin
	if o.Repository = p.text(fields["git"], "the address of the repository"); o.Repository != "" && !isRepository(o.Repository) {
		p.add(fields["git"], "wrong-part", fmt.Sprintf("%q is not the address of a public Git repository", o.Repository), "Use the form https://github.com/owner/name, without a user name or a port.")
	}
	// Not through text, because YAML can take some commits for numbers.
	if o.Commit = fields["commit"].Value; fields["commit"].Kind != yaml.ScalarNode || !commitPattern.MatchString(o.Commit) {
		p.add(fields["commit"], "wrong-commit", "\"commit\" must be the full number of a commit", "It has 40 characters, from 0 to 9 and a to f. A tag or a branch can change, so Harbour does not accept them.")
	}
	o.File = p.partFile(fields["file"])
	if len(p.problems) > before {
		return nil
	}
	return &o
}

func isRepository(address string) bool {
	found := repositoryPattern.FindStringSubmatch(address)
	if found == nil || len(address) > maxAddress {
		return false
	}
	for name := range strings.SplitSeq(found[2], "/") {
		if strings.Trim(name, ".") == "" {
			return false
		}
	}
	site, err := ParseSite(found[1])
	return err == nil && site.Host == found[1] && !strings.HasPrefix(site.Host, "*")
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
	from := map[string]string{}
	for i, step := range found.steps {
		for _, output := range step.Outputs {
			if other, used := from[output.Name]; used {
				p.add(fields["steps"].Content[i], "repeated-output", fmt.Sprintf("%q and %q both have the output %s", other, step.Name, output.Name), "Give one of them another name, because a recipe takes an output from the part as a whole.")
			}
			from[output.Name] = step.Name
		}
		for _, in := range found.inputs {
			if step.sets(in.Name) {
				p.add(fields["steps"].Content[i], "hidden-input", fmt.Sprintf("%q sets the variable %s, which is also an input", step.Name, in.Name), "Give one of them another name.")
			}
		}
	}
}

func (p *parser) inputs(node *yaml.Node) []Input {
	if node.Kind != yaml.MappingNode || len(node.Content)/2 > maxInputs {
		p.add(node, "wrong-type", fmt.Sprintf("\"inputs\" must be a list of at most %d inputs, each with its own lines", maxInputs), "Example: \"SCRIPT: {default: test}\"")
		return nil
	}
	var inputs []Input
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		switch {
		case !envPattern.MatchString(key.Value):
			p.add(key, "wrong-variable", fmt.Sprintf("%q cannot be the name of an input", key.Value), "Commands get an input as a variable, so use letters, digits and underscores.")
		case slices.ContainsFunc(inputs, func(in Input) bool { return in.Name == key.Value }):
			p.add(key, "repeated-key", fmt.Sprintf("%q appears twice in \"inputs\"", key.Value), "Keep one of them.")
		default:
			inputs = append(inputs, p.input(key.Value, value))
		}
	}
	return inputs
}

func (p *parser) input(name string, node *yaml.Node) Input {
	return p.kind(name, node, "an input", inputKeys)
}

// kind reads the description of an input or an output.
func (p *parser) kind(name string, node *yaml.Node, what string, keys []string) Input {
	in := Input{Name: name, Type: "text", Required: true}
	if node.Tag == "!!null" {
		return in // Only the name: a text that must be given.
	}
	fields := p.fields(node, what, keys)
	if n := fields["about"]; n != nil {
		in.About = p.line(n, "\"about\"")
	}
	if n := fields["type"]; n != nil {
		if in.Type = n.Value; n.Kind != yaml.ScalarNode || !slices.Contains([]string{"text", "number", "bool"}, in.Type) {
			p.add(n, "wrong-type", fmt.Sprintf("%q cannot be the type of %s", n.Value, what), "Use text, number or bool.")
			in.Type = "text"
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
			in.Options = options
		}
	}
	if n := fields["default"]; n != nil {
		in.Default, _ = p.value(n, in)
		in.Required = false
	}
	return in
}

// value reads a value for an input, as the variable will have it.
func (p *parser) value(node *yaml.Node, in Input) (string, bool) {
	value := node.Value
	if node.Tag == "!!null" {
		value = ""
	}
	switch {
	case node.Kind != yaml.ScalarNode:
		p.add(node, "wrong-input", fmt.Sprintf("the value of %s must be one value", in.Name), "")
	case len(value) > maxInput || strings.ContainsRune(value, 0):
		p.add(node, "wrong-input", fmt.Sprintf("the value of %s can have %d bytes and no zero byte", in.Name, maxInput), "")
	case in.Type == "number" && !numberPattern.MatchString(value):
		p.add(node, "wrong-input", fmt.Sprintf("%s must be a whole number, and %q is not", in.Name, value), "")
	case in.Type == "bool" && !strings.EqualFold(value, "true") && !strings.EqualFold(value, "false"):
		p.add(node, "wrong-input", fmt.Sprintf("%s must be true or false, and %q is not", in.Name, value), "")
	default:
		if in.Type == "bool" {
			value = strings.ToLower(value)
		}
		if len(in.Options) > 0 && !slices.Contains(in.Options, value) {
			p.add(node, "wrong-input", fmt.Sprintf("%q is not possible for %s", value, in.Name), "Use one of: "+strings.Join(in.Options, ", ")+".")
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
		step.Part = found.from
		step.Name = name + ": " + step.Name
		step.Dir = path.Join(dir, step.Dir)
		step.Keep, step.Reports = below(dir, step.Keep), below(dir, step.Reports)
		if step.If != nil {
			step.If = &Condition{Changed: below(dir, step.If.Changed), Branch: step.If.Branch}
		}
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
		if step.Values != nil {
			own := step.Values
			step.Values = make(map[string]Value, len(own))
			for variable, value := range own {
				step.Values[variable] = Value{name + ": " + value.Step, value.Output}
				delete(step.Env, variable)
			}
		}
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
		sets := slices.ContainsFunc(found.inputs, func(in Input) bool { return in.Name == listed }) ||
			slices.ContainsFunc(found.steps, func(step Step) bool { return step.sets(listed) })
		if sets {
			p.add(use, "hidden-list", fmt.Sprintf("the recipe has a list of values for %s, and the part %q sets that variable itself", listed, name), "Give the variable in the recipe another name.")
		}
	}
}

// with finds a value for every input of a part.
func (p *parser) with(use, node *yaml.Node, name string, found *part) map[string]string {
	names := make([]string, len(found.inputs))
	for i, in := range found.inputs {
		names[i] = in.Name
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
		switch value := given[in.Name]; {
		case slices.Contains(p.listed, in.Name): // Refused already.
		case value != nil && value.Kind == yaml.MappingNode:
			p.request(in.Name, value, &in)
		case value != nil:
			values[in.Name], _ = p.value(value, in)
		case in.Required:
			p.add(use, "missing-input", fmt.Sprintf("the part %q needs a value for %s", name, in.Name), fmt.Sprintf("Add \"with: {%s: value}\" to this step.", in.Name))
		default:
			values[in.Name] = in.Default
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
