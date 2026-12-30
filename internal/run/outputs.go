// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/recipe"
)

const (
	outputVariable = "HARBOUR_OUTPUT"
	maxOutput      = 256 << 10 // Of all outputs of one step, before they are checked.
)

// outputFile is where a step writes its outputs. Each step has its own file.
func (p place) outputFile() string { return fmt.Sprintf("%s/.harbour-output-%d", home, p.at+1) }

// outputs reads the values that a step hands on. They come from code that nobody
// trusts, so a later step only gets them as variables, and never as a part of
// its command.
func (r *runner) outputs(ctx context.Context, machine engine.Machine, step recipe.Step, at place, result *StepResult) error {
	var out, problems bytes.Buffer
	code, err := machine.Exec(ctx, engine.Command{
		Args:   []string{engine.HelperPath, "output", at.outputFile()},
		Stdout: &limitedWriter{to: &out, left: maxOutput},
		Stderr: &limitedWriter{to: &problems, left: 4 << 10},
	})
	if err != nil {
		return cause(ctx, err)
	}
	if code != 0 {
		return stop(Failed, "the outputs of %q could not be read: %s", step.Name, strings.TrimPrefix(strings.TrimSpace(problems.String()), "harbour-guest: "))
	}
	values, err := readOutputs(step.Outputs, out.String())
	if err != nil {
		return stop(Failed, "%q ended without an error, but %v", step.Name, err)
	}
	r.values[at.at] = values
	result.Outputs = make(map[string]string, len(values))
	for name, value := range values {
		result.Outputs[name] = r.common.secrets.Hide(logsafe.Clean(value))
	}
	return nil
}

// readOutputs reads "NAME=value" lines. The last line of a name counts.
func readOutputs(wanted []recipe.Output, text string) (map[string]string, error) {
	values := make(map[string]string, len(wanted))
	for line := range strings.Lines(text) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			continue
		}
		name, value, found := strings.Cut(line, "=")
		if !found {
			return nil, fmt.Errorf("a line in its file of outputs is not NAME=value: %.60q", line)
		}
		if !slices.ContainsFunc(wanted, func(output recipe.Output) bool { return output.Name == name }) {
			return nil, fmt.Errorf("it wrote the output %.60q, which the recipe does not list", name)
		}
		values[name] = value
	}
	for _, output := range wanted {
		value, written := values[output.Name]
		if !written {
			return nil, fmt.Errorf("it did not write its output %s", output.Name)
		}
		if err := output.Check(value); err != nil {
			return nil, fmt.Errorf("its output %s does not fit: %w", output.Name, err)
		}
	}
	return values, nil
}

// taken returns the variables that a step gets from earlier ones.
func (r *runner) taken(step recipe.Step) (map[string]string, error) {
	all := make(map[string]string, len(step.Values))
	for variable, from := range step.Values {
		at := slices.IndexFunc(r.recipe.Steps, func(other recipe.Step) bool { return other.Name == from.Step })
		if at < 0 || r.values[at] == nil {
			return nil, fmt.Errorf("the output %s of %q is missing", from.Output, from.Step)
		}
		all[variable] = r.values[at][from.Output]
	}
	return all, nil
}
