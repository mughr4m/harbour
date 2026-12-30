// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package recipe

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

var (
	outputKeys = []string{"about", "type", "options"}
	fromKeys   = []string{"from", "output"}
)

// Output is a small value that a step hands to later steps.
type Output struct {
	Name    string   `json:"name"`
	About   string   `json:"about,omitempty"`
	Type    string   `json:"type"`
	Options []string `json:"options,omitempty"`
}

// Value is the output of an earlier step, which a later one gets as a variable.
type Value struct {
	Step   string `json:"step"`
	Output string `json:"output"`
}

// Check compares a value with what the recipe promises about it.
func (o Output) Check(value string) error {
	switch {
	case len(value) > maxInput:
		return fmt.Errorf("it has more than %d bytes", maxInput)
	case strings.ContainsRune(value, 0) || !utf8.ValidString(value):
		return errors.New("it is not text")
	case o.Type == "number" && !numberPattern.MatchString(value):
		return errors.New("it is not a whole number")
	case o.Type == "bool" && value != "true" && value != "false":
		return errors.New("it is not true or false")
	case len(o.Options) > 0 && !slices.Contains(o.Options, value):
		return errors.New("it is not one of " + strings.Join(o.Options, ", "))
	}
	return nil
}

// outputs reads what a step hands on.
func (p *parser) outputs(node *yaml.Node) []Output {
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 || len(node.Content)/2 > maxInputs {
		p.add(node, "wrong-type", fmt.Sprintf("\"outputs\" must be a list of 1 to %d outputs, each with its own line", maxInputs), "Example: \"VERSION: {type: text}\"")
		return nil
	}
	var outputs []Output
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		switch {
		case !envPattern.MatchString(key.Value):
			p.add(key, "wrong-variable", fmt.Sprintf("%q cannot be the name of an output", key.Value), "Use letters, digits and underscores.")
		case slices.ContainsFunc(outputs, func(o Output) bool { return o.Name == key.Value }):
			p.add(key, "repeated-key", fmt.Sprintf("%q appears twice in \"outputs\"", key.Value), "Keep one of them.")
		default:
			in := p.kind(key.Value, value, "an output", outputKeys)
			outputs = append(outputs, Output{in.Name, in.About, in.Type, in.Options})
		}
	}
	return outputs
}

// request is a variable that gets its value from an earlier step. The step is
// found when all steps are known.
type request struct {
	node     *yaml.Node
	variable string
	from     string
	output   string
	input    *Input // Of a part, if the value is for one.
}

// request reads "{from: step, output: name}".
func (p *parser) request(variable string, node *yaml.Node, input *Input) {
	fields := p.fields(node, "a value from another step", fromKeys)
	if fields["from"] == nil {
		p.add(node, "wrong-from", fmt.Sprintf("the value of %s must be text, or name the step that it comes from", variable), "Example: \"{from: Version, output: "+variable+"}\"")
		return
	}
	r := request{node: node, variable: variable, output: variable, input: input, from: p.line(fields["from"], "the name of the step")}
	if n := fields["output"]; n != nil {
		if r.output = n.Value; n.Kind != yaml.ScalarNode || !envPattern.MatchString(r.output) {
			p.add(n, "wrong-variable", fmt.Sprintf("%q cannot be the name of an output", n.Value), "Use letters, digits and underscores.")
			return
		}
	}
	if r.from != "" {
		p.requests = append(p.requests, r)
	}
}

// connect finds the step behind each request.
func (p *parser) connect(steps []Step, entries []entry) {
	together := Together(order(steps))
	for i, e := range entries {
		for _, r := range e.requests {
			if len(p.problems) == maxProblems {
				return
			}
			at := slices.IndexFunc(entries[:i], func(other entry) bool { return other.name == r.from })
			if at < 0 {
				p.add(r.node, "wrong-from", fmt.Sprintf("%q takes %s from %q, which is not a step above it", e.name, r.variable, r.from), "Use the name of a step above it.")
				continue
			}
			from, found := -1, Output{}
			var names []string
			for j := entries[at].from; j < entries[at].to; j++ {
				for _, output := range steps[j].Outputs {
					if names = append(names, output.Name); output.Name == r.output {
						from, found = j, output
					}
				}
			}
			if from < 0 {
				fix := fmt.Sprintf("Add \"outputs: {%s: {type: text}}\" to it.", r.output)
				if entries[at].isPart() {
					fix = "To see the outputs of a part: harbour parts"
				}
				if near := closest(r.output, names); near != "" {
					fix = fmt.Sprintf("Did you mean %q?", near)
				} else if len(names) > 0 {
					fix = "It has: " + strings.Join(names, ", ") + "."
				}
				p.add(r.node, "wrong-from", fmt.Sprintf("%q has no output %s", r.from, r.output), fix)
				continue
			}
			if in := r.input; in != nil && !in.takes(found) {
				p.add(r.node, "wrong-from", fmt.Sprintf("the output %s of %q can have values that are not possible for the input %s", r.output, r.from, in.Name), "Give both the same \"type\" and \"options\".")
				continue
			}
			for j := e.from; j < e.to; j++ {
				if together[from][j] {
					p.add(r.node, "wrong-from", fmt.Sprintf("%q can start before %q has its output %s", e.name, r.from, r.output), fmt.Sprintf("Add %q to the \"needs\" of %q.", r.from, e.name))
					break
				}
				values := make(map[string]Value, len(steps[j].Values)+1)
				for name, value := range steps[j].Values {
					values[name] = value
				}
				values[r.variable] = Value{steps[from].Name, r.output}
				steps[j].Values = values
				delete(steps[j].Env, r.variable) // The value of the recipe does not count here.
			}
		}
	}
}

// takes reports whether every value of an output is possible for the input.
func (in *Input) takes(output Output) bool {
	if in.Type != "text" && in.Type != output.Type {
		return false
	}
	return len(in.Options) == 0 || len(output.Options) > 0 &&
		!slices.ContainsFunc(output.Options, func(option string) bool { return !slices.Contains(in.Options, option) })
}

// sets reports whether a step has its own value for a variable.
func (s *Step) sets(name string) bool {
	_, fixed := s.Env[name]
	_, taken := s.Values[name]
	return fixed || taken
}
