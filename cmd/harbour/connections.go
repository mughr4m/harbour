// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/source"
	"github.com/mughr4m/harbour/internal/trigger"
)

// projectSites are the sites that runs of one project can contact.
type projectSites struct {
	Project     string           `json:"project"`
	Triggers    []int            `json:"triggers,omitempty"`
	Complete    bool             `json:"complete"` // False if a part is not on this computer yet, or the recipe has a problem.
	Problem     string           `json:"problem,omitempty"`
	Connections []run.Connection `json:"connections"`
}

// reached is what one step of a saved run contacted.
type reached struct {
	Run         string    `json:"run"`
	Project     string    `json:"project,omitempty"`
	Step        string    `json:"step"`
	Time        time.Time `json:"time"` // The start of the step.
	Site        string    `json:"site"`
	Connections int       `json:"connections"`
	Sent        int64     `json:"bytes_sent"`
	Received    int64     `json:"bytes_received"`
}

// connectionsCommand lists the sites that Harbour can contact, or those that the
// saved runs did contact. It contacts none.
func connectionsCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("connections", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "")
	past := flags.Bool("runs", false, "")
	start, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return code
	}
	data, err := dataFolder()
	if err != nil {
		return problem(stderr, err)
	}
	if *past {
		if start != "" {
			fmt.Fprintln(stderr, "harbour: --runs shows all saved runs and takes no folder. For one run: harbour show")
			return exitMistake
		}
		return showReached(data, *asJSON, stdout, stderr)
	}
	root, err := source.FindRoot(start, recipe.FileName)
	if err != nil && start != "" {
		fmt.Fprintln(stderr, "harbour:", err)
		return exitMistake
	}
	list, err := trigger.Read(data)
	if err != nil {
		return problem(stderr, err)
	}
	ctx, release := stoppable()
	defer release()
	projects := possible(ctx, data, root, list)
	if ctx.Err() != nil {
		return exitCanceled
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"version": 1, "engine": run.EngineConnection, "projects": projects})
	} else {
		showPossible(stdout, projects)
	}
	for _, one := range projects {
		if one.Problem != "" {
			return exitMistake
		}
	}
	return exitPassed
}

// possible looks at the chosen project and at every project with a trigger,
// because the background service starts those without a question.
func possible(ctx context.Context, data, root string, list *trigger.List) []*projectSites {
	projects := []*projectSites{}
	add := func(folder string) *projectSites {
		for _, one := range projects {
			if one.Project == folder {
				return one
			}
		}
		one := &projectSites{Project: folder, Connections: []run.Connection{}}
		found, complete, err := run.Connections(ctx, folder, data)
		one.Complete = complete
		if err != nil {
			one.Problem = err.Error()
		}
		one.Connections = append(one.Connections, found...)
		projects = append(projects, one)
		return one
	}
	if root != "" {
		add(root)
	}
	for _, each := range list.Triggers {
		one := add(each.Folder)
		one.Triggers = append(one.Triggers, each.ID)
	}
	return projects
}

func showPossible(out io.Writer, projects []*projectSites) {
	fmt.Fprintln(out, "Harbour has no telemetry and no server of its own. It can contact only these sites:")
	fmt.Fprintf(out, "\n%s, when it starts for the first time on this computer\n  %s\n", run.EngineConnection.Name, strings.Join(run.EngineConnection.Sites, ", "))
	for _, project := range projects {
		fmt.Fprintf(out, "\n%s", plainText(project.Project))
		if len(project.Triggers) > 0 {
			fmt.Fprintf(out, " (started by %s)", phrase.Count(len(project.Triggers), "trigger"))
		}
		fmt.Fprintln(out)
		switch {
		case project.Problem != "":
			fmt.Fprintf(out, "  Its sites are unknown: %s\n", plainText(project.Problem))
		case len(project.Connections) == 0:
			fmt.Fprintln(out, "  No site.")
		}
		for _, one := range project.Connections {
			when := "in every run of the step"
			if one.Purpose != run.ForStep {
				when = "until this computer has it"
			}
			fmt.Fprintf(out, "  %s %s, %s\n    %s", one.Purpose, plainText(one.Name), when, plainText(strings.Join(one.Sites, ", ")))
			if one.More {
				fmt.Fprint(out, ", and the download server that this registry names")
			}
			fmt.Fprintln(out)
		}
		if !project.Complete && project.Problem == "" {
			fmt.Fprintln(out, "  The list is not complete, because a part is not on this computer yet. To download it: harbour fetch")
		}
	}
	if len(projects) == 0 {
		fmt.Fprintln(out, "\nThis folder is in no project with a recipe, and no project has a trigger.")
	}
	fmt.Fprint(out, `
To limit this:
  harbour fetch            Download images and parts in advance
  harbour run --offline    Open no connection in this run
  network: in harbour.yml  Name the sites that a step can reach. Without it, a step reaches none
  harbour trigger pause    Start nothing automatically

To see what the saved runs reached: harbour connections --runs
`)
}

// showReached lists the sites of all saved runs, the oldest first.
func showReached(data string, asJSON bool, stdout, stderr io.Writer) int {
	entries, err := os.ReadDir(filepath.Join(data, "runs"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return problem(stderr, err)
	}
	all := []reached{}
	damaged := 0
	for _, entry := range entries {
		text, err := os.ReadFile(filepath.Join(data, "runs", entry.Name(), "result.json"))
		if errors.Is(err, os.ErrNotExist) {
			continue // It is still active.
		}
		var result run.Result
		if err != nil || json.Unmarshal(text, &result) != nil {
			damaged++
			continue
		}
		for _, step := range result.Steps {
			began := result.Started.Add(time.Duration(result.Waited+step.Began) * time.Millisecond)
			for _, site := range step.Sites {
				all = append(all, reached{result.ID, result.Project, step.Name, began, site.Site, site.Connections, site.Sent, site.Received})
			}
		}
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"version": 1, "reached": all})
	} else {
		last := ""
		for _, one := range all {
			if one.Run != last {
				fmt.Fprintf(stdout, "%s  %s\n", one.Run, plainText(one.Project))
				last = one.Run
			}
			fmt.Fprintf(stdout, "  %s  %s: %s, %s, %s received, %s sent\n", one.Time.Local().Format("2006-01-02 15:04:05"), plainText(one.Step), plainText(one.Site),
				phrase.Count(one.Connections, "connection"), phrase.Size(one.Received), phrase.Size(one.Sent))
		}
		if len(all) == 0 {
			fmt.Fprintln(stdout, "No step of a saved run reached a site.")
		}
	}
	if damaged > 0 {
		fmt.Fprintf(stderr, "harbour: %s cannot be read and is missing here\n", phrase.Count(damaged, "damaged result"))
		return exitProblem
	}
	return exitPassed
}
