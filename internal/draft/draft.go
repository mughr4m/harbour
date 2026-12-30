// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package draft writes a first recipe for a project. It only reads files, and
// takes them for text from a stranger: it starts no program of the project, and
// follows no link.
package draft

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mughr4m/harbour/internal/pick"
	"github.com/mughr4m/harbour/internal/recipe"
)

const (
	maxFile = 8 << 20 // Lockfiles are large.
	maxLeft = 20      // Files that are listed as not covered.

	schema = "https://raw.githubusercontent.com/mughr4m/harbour/main/docs/harbour.schema.json"
)

//go:embed rules/*.yml
var ruleFiles embed.FS

// rule says how a recipe for one tool is made. The rules are data files, so a new
// tool needs no change here.
type rule struct {
	Name     string    `yaml:"name"`
	Tool     string    `yaml:"tool"`
	Files    []string  `yaml:"files"` // One of them in the root folder shows that the project uses the tool.
	Versions []version `yaml:"versions"`
	Default  string    `yaml:"default"`
	Steps    []group   `yaml:"steps"`

	// Other files that need attention, with a sentence about them.
	Left []left `yaml:"left"`
}

// version finds the version of the tool. The first one that fits counts.
type version struct {
	condition `yaml:",inline"`
	Least     bool `yaml:"least"` // The file names the oldest possible version.
}

// group is one step of the draft. The first choice that fits makes it.
type group struct {
	Choices []choice `yaml:"choices"`
	None    string   `yaml:"none"` // What to say if no choice fits.
}

type choice struct {
	When    []condition       `yaml:"when"`
	Name    string            `yaml:"name"`
	Run     string            `yaml:"run"` // Empty if the project needs no such step.
	Network []string          `yaml:"network"`
	Env     map[string]string `yaml:"env"`
	Needs   []string          `yaml:"needs"`
	Reports []string          `yaml:"reports"`
	Values  map[string]string `yaml:"values"` // For the later steps.
	Note    string            `yaml:"note"`
}

// condition looks for a file, and for a text in it.
type condition struct {
	File  []string `yaml:"file"`  // Patterns. One of them must fit.
	Key   string   `yaml:"key"`   // The place of the text in a JSON file, such as scripts.test.
	Match string   `yaml:"match"` // A regular expression. Its named groups are values for the commands.
	Not   bool     `yaml:"not"`
}

type left struct {
	File  []string `yaml:"file"`
	About string   `yaml:"about"`
}

// Draft is a recipe that nobody has approved yet.
type Draft struct {
	Text    []byte
	Found   []Reason // Why each part of it is there.
	Left    []string // What it does not cover.
	Sites   []string
	Starter bool // Nothing in the project was understood.
}

// Reason connects a part of the draft with a file of the project.
type Reason struct{ What, File string }

func rules() ([]rule, error) {
	entries, err := ruleFiles.ReadDir("rules")
	if err != nil {
		return nil, err
	}
	all := make([]rule, 0, len(entries))
	for _, entry := range entries {
		data, err := ruleFiles.ReadFile("rules/" + entry.Name())
		if err != nil {
			return nil, err
		}
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		decoder.KnownFields(true)
		var one rule
		if err := decoder.Decode(&one); err != nil {
			return nil, fmt.Errorf("%s: %w", entry.Name(), err)
		}
		all = append(all, one)
	}
	return all, nil
}

// project gives the rules a view of the files.
type project struct {
	root  *os.Root
	names []string
	read  map[string]string
	large []string
}

// Make reads a project and drafts its recipe. The names are those of the files
// that a run would copy.
func Make(folder string, names []string) (*Draft, error) {
	all, err := rules()
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	p := &project{root: root, names: names, read: map[string]string{}}

	type use struct {
		rule   rule
		reason string // The file that shows the use.
	}
	var used []use
	for _, one := range all {
		if one.Tool == "" {
			continue
		}
		if file := p.first(one.Files); file != "" {
			used = append(used, use{one, file})
		}
	}
	d := &Draft{Starter: len(used) == 0}
	var tools, steps yaml.Node
	tools.Kind, steps.Kind = yaml.MappingNode, yaml.SequenceNode
	for _, u := range used {
		found, reason := p.version(&u.rule)
		comment := "From " + shown(reason)
		if reason == "" {
			reason, comment = u.reason, "The default of harbour init"
			d.Left = append(d.Left, fmt.Sprintf("No file names one version of %s, so the draft uses %s.", u.rule.Name, found))
		}
		d.Found = append(d.Found, Reason{u.rule.Name + " " + found, shown(reason)})
		value := scalar(found)
		value.Style, value.LineComment = yaml.DoubleQuotedStyle, comment
		tools.Content = append(tools.Content, scalar(u.rule.Tool), value)

		prefix := ""
		if len(used) > 1 {
			prefix = u.rule.Name + ": "
		}
		values, present := map[string]string{}, []string{}
		for _, group := range u.rule.Steps {
			at, reason := p.choose(group, values, u.reason)
			if at < 0 {
				if group.None != "" {
					d.Left = append(d.Left, group.None)
				}
				continue
			}
			c := group.Choices[at]
			if c.Note != "" {
				d.Left = append(d.Left, c.Note)
			}
			maps.Copy(values, c.Values)
			if c.Run == "" {
				continue
			}
			run := fill(c.Run, values)
			if strings.Contains(run, "{{") {
				d.Left = append(d.Left, fmt.Sprintf("The step %q is missing, because the draft does not install the packages that it needs.", prefix+c.Name))
				continue
			}
			c.Run = run
			d.Found = append(d.Found, Reason{prefix + c.Name, shown(reason)})
			steps.Content = append(steps.Content, step(c, prefix, reason, present))
			present = append(present, c.Name)
			for _, site := range c.Network {
				if !slices.Contains(d.Sites, site) {
					d.Sites = append(d.Sites, site)
				}
			}
		}
	}
	d.Left = append(d.Left, p.left(all)...)

	document := &yaml.Node{Kind: yaml.MappingNode}
	document.Content = append(document.Content, scalar("version"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"})
	if len(steps.Content) == 0 {
		// A recipe needs a step, and this one shows that everything works.
		steps.Content = append(steps.Content, step(choice{Name: "Look around", Run: "ls -la\necho \"Replace this step with the command that tests the project.\""}, "", "", nil))
		d.Left = append(d.Left, "No command that tests the project was found. The step in the draft only lists the files.")
	}
	if len(tools.Content) > 0 {
		document.Content = append(document.Content, scalar("tools"), &tools)
	} else {
		document.Content = append(document.Content, scalar("image"), scalar("docker.io/library/debian:13"))
	}
	document.Content = append(document.Content, scalar("steps"), &steps)

	var out bytes.Buffer
	fmt.Fprintf(&out, "# yaml-language-server: $schema=%s\n# Drafted by harbour init. Read the commands and the sites before the first run.\n", schema)
	if len(d.Left) > 0 {
		out.WriteString("#\n# Not covered:\n")
		for _, text := range d.Left {
			fmt.Fprintf(&out, "# - %s\n", text)
		}
	}
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := errors.Join(encoder.Encode(document), encoder.Close()); err != nil {
		return nil, err
	}
	d.Text = out.Bytes()
	if _, err := recipe.Parse(d.Text, nil); err != nil {
		return nil, fmt.Errorf("the draft has a mistake, which is a problem of Harbour: %w", err)
	}
	return d, nil
}

func scalar(value string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	if strings.Contains(value, "\n") {
		node.Style = yaml.LiteralStyle
	}
	return node
}

func list(values []string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
	for _, value := range values {
		node.Content = append(node.Content, scalar(value))
	}
	return node
}

func step(c choice, prefix, reason string, present []string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.MappingNode}
	add := func(key string, value *yaml.Node) { node.Content = append(node.Content, scalar(key), value) }
	name := scalar(prefix + c.Name)
	if reason != "" {
		name.LineComment = "From " + shown(reason)
	}
	add("name", name)
	needs := slices.DeleteFunc(slices.Clone(c.Needs), func(need string) bool { return !slices.Contains(present, need) })
	// Without the key, a step waits for all steps above it. That is right for
	// several tools, because steps at the same time must name the same sites.
	if prefix == "" && len(present) > 0 && len(c.Needs) > 0 {
		add("needs", list(needs))
	}
	if len(c.Network) > 0 {
		add("network", list(c.Network))
	}
	if len(c.Env) > 0 {
		env := &yaml.Node{Kind: yaml.MappingNode}
		for _, name := range slices.Sorted(maps.Keys(c.Env)) {
			env.Content = append(env.Content, scalar(name), scalar(c.Env[name]))
		}
		add("env", env)
	}
	add("run", scalar(strings.TrimSpace(c.Run)))
	if len(c.Reports) > 0 {
		add("reports", list(c.Reports))
	}
	return node
}

// fill puts the values into a command.
func fill(run string, values map[string]string) string {
	for name, value := range values {
		run = strings.ReplaceAll(run, "{{"+name+"}}", value)
	}
	return run
}

// covers reports whether a pattern fits a file that is there. Links do not count.
func (p *project) covers(pattern, name string) bool {
	if !pick.Match(pattern, name) {
		return false
	}
	info, err := p.root.Lstat(name)
	return err == nil && info.Mode().IsRegular()
}

// first returns the first file that one of the patterns covers.
func (p *project) first(patterns []string) string {
	for _, pattern := range patterns {
		if at := slices.IndexFunc(p.names, func(name string) bool { return p.covers(pattern, name) }); at >= 0 {
			return p.names[at]
		}
	}
	return ""
}

func (p *project) version(r *rule) (found, reason string) {
	for _, v := range r.Versions {
		values := map[string]string{}
		file, ok := p.fits(v.condition, values)
		if !ok || values["version"] == "" {
			continue
		}
		if !v.Least {
			return values["version"], file
		}
		return newer(values["version"], r.Default), file
	}
	return r.Default, ""
}

// newer compares two versions by their numbers.
func newer(a, b string) string {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(x), len(y)) {
		one, _ := strconv.Atoi(x[i])
		two, _ := strconv.Atoi(y[i])
		if one != two {
			if one > two {
				return a
			}
			return b
		}
	}
	return b
}

// choose finds the first choice that fits, and the file that decided it.
func (p *project) choose(g group, values map[string]string, reason string) (int, string) {
next:
	for i, c := range g.Choices {
		found, because := map[string]string{}, ""
		for _, condition := range c.When {
			file, ok := p.fits(condition, found)
			if !ok {
				continue next
			}
			if because == "" {
				because = file
			}
		}
		maps.Copy(values, found)
		if because == "" {
			because = reason
		}
		return i, because
	}
	return -1, ""
}

// safeValue is what a file of the project can put into a command.
var safeValue = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// fits reports whether a condition is true, and collects the values in the text.
func (p *project) fits(c condition, values map[string]string) (file string, ok bool) {
	for _, pattern := range c.File {
		for _, name := range p.names {
			if !p.covers(pattern, name) {
				continue
			}
			if c.Key == "" && c.Match == "" {
				return name, !c.Not
			}
			if p.contains(c, name, values) {
				return name, !c.Not
			}
		}
	}
	return "", c.Not
}

func (p *project) contains(c condition, name string, values map[string]string) bool {
	text, err := p.text(name)
	if err != nil {
		return false
	}
	if c.Key != "" {
		if text, err = value(text, c.Key); err != nil {
			return false
		}
	}
	if c.Match == "" {
		return true
	}
	pattern := regexp.MustCompile(c.Match) // A test compiles all of them.
	found := pattern.FindStringSubmatch(text)
	if found == nil {
		return false
	}
	for i, name := range pattern.SubexpNames() {
		if name == "" {
			continue
		}
		if !safeValue.MatchString(found[i]) {
			return false
		}
		values[name] = found[i]
	}
	return true
}

// text reads a file of the project once.
func (p *project) text(name string) (string, error) {
	if text, ok := p.read[name]; ok {
		return text, nil
	}
	info, err := p.root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("it is not an ordinary file")
	}
	if info.Size() > maxFile {
		if !slices.Contains(p.large, name) {
			p.large = append(p.large, name)
		}
		return "", errors.New("it is too large")
	}
	file, err := p.root.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxFile))
	if err != nil {
		return "", err
	}
	text := strings.ReplaceAll(strings.TrimPrefix(string(data), "\ufeff"), "\r\n", "\n")
	p.read[name] = text
	return text, nil
}

// value returns a value of a JSON file, by its keys with dots between them.
func value(text, key string) (string, error) {
	var at any
	if err := json.Unmarshal([]byte(text), &at); err != nil {
		return "", err
	}
	for name := range strings.SplitSeq(key, ".") {
		object, _ := at.(map[string]any)
		var ok bool
		if at, ok = object[name]; !ok {
			return "", fs.ErrNotExist
		}
	}
	found, ok := at.(string)
	if !ok {
		return "", errors.New("it is not text")
	}
	return found, nil
}

// left lists files that show more work for the recipe.
func (p *project) left(all []rule) (texts []string) {
	for _, name := range p.large {
		texts = append(texts, fmt.Sprintf("%s was not read, because it is larger than %d MB.", shown(name), maxFile>>20))
	}
	for _, one := range all {
		for _, l := range one.Left {
			if file := p.first(l.File); file != "" {
				texts = append(texts, shown(file)+": "+l.About)
			}
		}
	}
	if len(texts) > maxLeft {
		texts = texts[:maxLeft]
	}
	return texts
}

// shown makes the name of a file safe for a comment and a terminal.
func shown(name string) string {
	if len(name) > 100 {
		name = "…/" + path.Base(name)
	}
	quoted := strconv.QuoteToGraphic(name)
	if len(quoted) > 200 {
		return "a file with a long name"
	}
	if quoted == `"`+name+`"` {
		return name
	}
	return quoted
}
