// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/source"
)

// partsCommand shows what the parts of a recipe need, also before a step uses
// them. It is the way to download a part without running it.
func partsCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("parts", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "")
	start, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return code
	}
	project, err := source.FindRoot(start, recipe.FileName)
	if err != nil {
		fmt.Fprintln(stderr, "harbour:", err)
		return exitMistake
	}
	data, err := dataFolder()
	if err != nil {
		return problem(stderr, err)
	}
	ctx, release := stoppable()
	defer release()
	found, err := run.Parts(ctx, project, data, sayTo(stderr))
	var problems recipe.Problems
	switch {
	case ctx.Err() != nil:
		return exitCanceled
	case errors.As(err, &problems):
		fmt.Fprintln(stderr, err)
		return exitMistake
	case err != nil:
		return problem(stderr, err)
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"version": 1, "parts": found})
		return exitPassed
	}
	if len(found) == 0 {
		fmt.Fprintln(stdout, "The recipe uses no parts.")
	}
	for i, part := range found {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		showPart(stdout, part)
	}
	return exitPassed
}

func showPart(out io.Writer, part recipe.Part) {
	fmt.Fprintf(out, "%s: %s from ", part.Name, phrase.Count(len(part.Steps), "step"))
	if part.Origin == nil {
		fmt.Fprintln(out, plainText(part.File))
	} else {
		fmt.Fprintf(out, "%s in %s\n  Commit: %s\n", plainText(part.Origin.File), part.Origin.Repository, part.Origin.Commit)
	}
	for _, in := range part.Inputs {
		fmt.Fprintf(out, "  Input %s: %s", in.Name, in.Type)
		if len(in.Options) > 0 {
			fmt.Fprintf(out, ", one of %q", in.Options)
		}
		if in.Required {
			fmt.Fprint(out, ", required")
		} else {
			fmt.Fprintf(out, ", default %q", in.Default)
		}
		if in.About != "" {
			fmt.Fprintf(out, ". %s", plainText(in.About))
		}
		fmt.Fprintln(out)
	}
	for _, output := range part.Outputs {
		fmt.Fprintf(out, "  Output %s: %s", output.Name, output.Type)
		if len(output.Options) > 0 {
			fmt.Fprintf(out, ", one of %q", output.Options)
		}
		if output.About != "" {
			fmt.Fprintf(out, ". %s", plainText(output.About))
		}
		fmt.Fprintln(out)
	}
	if len(part.Network) > 0 {
		fmt.Fprintf(out, "  Needs the sites: %s\n", strings.Join(part.Network, ", "))
	}
	if part.Root {
		fmt.Fprintln(out, "  Needs root: true")
	}
	for _, step := range part.Steps {
		fmt.Fprintf(out, "  %s\n", plainText(step.Name))
		for line := range strings.Lines(step.Run) {
			fmt.Fprintf(out, "    %s\n", plainText(strings.TrimSuffix(line, "\n")))
		}
	}
}
