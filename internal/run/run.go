// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package run tests one project in one throwaway virtual machine.
package run

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/gate"
	"github.com/mughr4m/harbour/internal/guest"
	"github.com/mughr4m/harbour/internal/junit"
	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/parts"
	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/source"
)

// Status is the outcome of a run or a step.
type Status string

// The outcomes. Every one except Passed means that the project was not shown to
// work.
const (
	Passed   Status = "passed"
	Failed   Status = "failed"   // A step ended with an error.
	Invalid  Status = "invalid"  // The recipe has mistakes.
	Refused  Status = "refused"  // The recipe asks for more than allowed.
	Exceeded Status = "exceeded" // The run went over its time, memory or disk limit.
	Canceled Status = "canceled" // Someone stopped the run.
	Broken   Status = "error"    // Harbour or the engine had a problem.
	Skipped  Status = "skipped"  // The step did not run. A reason says why, unless an earlier step ended the run.
)

// Result describes a finished run.
type Result struct {
	Member
	ID            string          `json:"id"`
	Status        Status          `json:"status"`
	Reason        string          `json:"reason,omitempty"`
	Canceled      *Request        `json:"canceled,omitempty"` // Who stopped it, and why.
	Problems      recipe.Problems `json:"problems,omitempty"`
	Project       string          `json:"project,omitempty"`
	Recipe        string          `json:"recipe_checksum,omitempty"`
	Image         string          `json:"image,omitempty"`
	ImageChecksum string          `json:"image_checksum,omitempty"`
	MoreImages    []UsedImage     `json:"more_images,omitempty"` // Of the other tools in the machine.
	Environment   *Environment    `json:"environment,omitempty"`
	Source        *source.Copy    `json:"source,omitempty"`
	Started       time.Time       `json:"started"`
	Offline       bool            `json:"offline,omitempty"`             // It opened no connection.
	Partial       bool            `json:"partial,omitempty"`             // Only one step was chosen, with those that it needs.
	Step          string          `json:"only_step,omitempty"`           // That step.
	Trigger       int             `json:"trigger,omitempty"`             // The one that started it. A person started the others.
	Waited        int64           `json:"waited_milliseconds,omitempty"` // For other runs to end.
	Milliseconds  int64           `json:"milliseconds"`                  // Without the time it waited.
	Slept         bool            `json:"slept,omitempty"`               // The computer went to sleep during the run.
	Steps         []StepResult    `json:"steps,omitempty"`
	Tests         *Tests          `json:"tests,omitempty"`
	Files         []File          `json:"files,omitempty"`
	Folder        string          `json:"folder,omitempty"`

	// Only the result of a whole set has these.
	Versions []*Result `json:"versions,omitempty"`
	NotRun   []string  `json:"versions_not_run,omitempty"` // The versions that were left out.
}

// StepResult describes one step.
type StepResult struct {
	Name         string            `json:"name"`
	Status       Status            `json:"status"`
	Reason       string            `json:"reason,omitempty"`          // Why the run left the step out.
	Since        string            `json:"passed_in,omitempty"`       // The run in which it passed with the same files.
	Outputs      map[string]string `json:"outputs,omitempty"`         // Without control characters and known secrets.
	Inputs       string            `json:"inputs_checksum,omitempty"` // Of what decides about a step with a condition about files.
	ExitCode     int               `json:"exit_code"`
	Began        int64             `json:"began_milliseconds"` // After the start of the run, without its wait.
	Milliseconds int64             `json:"milliseconds"`
	Sent         int64             `json:"bytes_sent"`
	Received     int64             `json:"bytes_received"`
	Sites        []gate.Traffic    `json:"sites,omitempty"` // The ones that it reached.
	Blocked      []gate.Blocked    `json:"blocked,omitempty"`
	Tests        *Tests            `json:"tests,omitempty"`
}

// Options say what to run and where.
type Options struct {
	ID      string       // Made by NewID. Empty for a new one.
	Folder  string       // Any folder inside the project.
	Input   source.Input // What to copy. The zero value is the folder with its uncommitted changes.
	Only    string       // The name or value of the versions to run. Empty for all.
	Failed  bool         // Only the versions that did not pass the last time.
	Step    string       // The name of the only step to run, with those that it needs. Empty for all.
	All     bool         // Also the steps whose condition is not true.
	Offline bool         // Open no connection. What is missing on this computer is listed before the start.
	Trigger int          // The number of the trigger that starts it, if there is one.
	Data    string       // Harbour's own folder.
	Version string       // Of Harbour.
	Engine  engine.Engine
	Emit    func(Event)

	// Awake keeps the computer awake until the returned function is called. Slept
	// reports whether it went to sleep after a time. Without them, a run does not
	// care about sleep.
	Awake func() (release func(), err error)
	Slept func(after time.Time) bool
}

const (
	stepUser   = 1000
	home       = "/home/harbour"
	work       = "/work"
	firstPort  = 3128 // Of the proxies inside the machine, one for each step that runs at the same time.
	stepMark   = "HARBOUR_STEP"
	doorMark   = "HARBOUR_DOOR"
	keepRuns   = 100
	keepBytes  = 5 << 30 // For all saved runs together.
	diskEvery  = time.Second
	setupTime  = 5 * time.Minute
	removeTime = 30 * time.Second
	relayTime  = 20 * time.Second
	doorGrace  = 2 * time.Second

	// The machine ends itself this long after the run should have ended. It can
	// spend a part of this time waiting for the copy of the project.
	graceTime = setupTime + 2*time.Minute
	maxIdle   = time.Minute
)

var errLateMachine = errors.New("the virtual machine was not ready in time")

// stopped is an outcome that is not a problem of Harbour itself.
type stopped struct {
	status  Status
	reason  string
	request *Request // Of the person who stopped it, if it is known.
}

func (s *stopped) Error() string { return s.reason }

func stop(status Status, format string, args ...any) error {
	return &stopped{status, fmt.Sprintf(format, args...), nil}
}

type runner struct {
	Options
	log    *journal
	result *Result
	recipe *recipe.Recipe
	common *common
	began  time.Time           // Unlike the time in the result, it is safe against changes of the clock.
	turn   time.Time           // When the wait for other runs was over.
	after  <-chan struct{}     // Closed when the version before this one has asked for its room.
	asked  func()              // Lets the next version ask.
	seen   *engine.Image       // The image of the machine, from the time before the wait.
	doors  int                 // The most steps that run at the same time.
	tools  []string            // The files with the other tools.
	env    map[string]string   // The variables that these tools need.
	values []map[string]string // The outputs of each step that has passed.

	collecting sync.Mutex // Guards what the steps hand over, which is the next group and parts of the result.

	tests     []junit.Test
	keptFiles int
	keptBytes int64
	lock      *os.File // Shows other programs that this run is alive.
	most      int64    // The memory for all runs together.
}

// Run tests a project and always returns a result.
func Run(ctx context.Context, options Options) *Result {
	if options.ID == "" {
		options.ID = NewID(time.Now())
	}
	r := newRunner(options)
	err := r.load(ctx)
	if err == nil && r.Awake != nil {
		if release, err := r.Awake(); err != nil {
			r.log.say("", "The computer can go to sleep during this run: %v", err)
		} else {
			defer release()
		}
	}
	if err == nil && (len(r.recipe.Versions) > 0 || r.Only != "" || r.Failed) {
		return r.versions(ctx)
	}
	defer r.common.close()
	if err == nil {
		r.common.needed = r.needed(r.recipe)
		err = r.start(ctx)
	}
	if err == nil {
		err = r.finish(ctx)
	}
	return r.end(ctx, err)
}

func newRunner(options Options) *runner {
	began := time.Now()
	return &runner{
		Options: options, log: newJournal(options.Emit), common: &common{}, began: began,
		asked:  func() {},
		result: &Result{ID: options.ID, Started: began.UTC(), Trigger: options.Trigger, Partial: options.Step != "", Step: options.Step, Offline: options.Offline},
	}
}

// end notes the outcome and saves the result.
func (r *runner) end(ctx context.Context, err error) *Result {
	r.conclude(ctx, r.asleep(err))
	r.result.Milliseconds = time.Since(r.began).Milliseconds() - r.result.Waited
	if err := r.save(); err != nil && r.result.Status == Passed {
		r.result.Status, r.result.Reason = Broken, "the result could not be saved: "+err.Error()
	}
	if r.lock != nil {
		r.lock.Close()
	}
	return r.result
}

// NewID makes the number of a run. Numbers sort by time.
func NewID(now time.Time) string {
	random := make([]byte, 3)
	_, _ = rand.Read(random)
	return now.UTC().Format("20060102-150405-") + hex.EncodeToString(random)
}

func (r *runner) conclude(ctx context.Context, err error) {
	var outcome *stopped
	switch {
	case err == nil:
		r.result.Status = Passed
	case errors.As(err, &outcome):
		r.result.Status, r.result.Reason, r.result.Canceled = outcome.status, outcome.reason, outcome.request
	case ctx.Err() != nil:
		if !errors.As(context.Cause(ctx), &outcome) {
			outcome = canceled
		}
		r.result.Status, r.result.Reason, r.result.Canceled = outcome.status, outcome.reason, outcome.request
	default:
		r.result.Status, r.result.Reason = Broken, err.Error()
	}
	r.result.Reason = r.log.without(r.result.Reason)
}

// start prepares everything up to the point where the run is on the list.
func (r *runner) start(ctx context.Context) error {
	if err := r.common.prepare(ctx, r); err != nil {
		return err
	}
	if err := r.allowed(ctx); err != nil {
		return err
	}
	folder := filepath.Join(r.Data, "runs", r.result.ID)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	r.result.Folder = folder
	if err := r.log.saveTo(filepath.Join(folder, logFile)); err != nil {
		return err
	}
	return r.announce()
}

// prepare gets the engine and Harbour's own folder ready. The versions of a set
// start one after another, and only the first one does this.
func (c *common) prepare(ctx context.Context, r *runner) error {
	if c.helper != "" {
		return nil
	}
	if err := r.Engine.Prepare(ctx); err != nil {
		return err
	}
	if err := c.present(ctx, r); err != nil {
		return err
	}
	return both(ctx, func(ctx context.Context) error {
		return c.clean(ctx, r)
	}, func(ctx context.Context) error {
		// Most runs do not wait, and then this is still true when they begin. A
		// problem shows up again when the image is needed.
		if image, err := r.Engine.Image(ctx, r.recipe.Exact(r.recipe.Image)); err == nil {
			r.seen = &image
		}
		return nil
	})
}

// clean removes what earlier runs left behind, and installs the helper.
func (c *common) clean(ctx context.Context, r *runner) error {
	if _, err := Recover(r.Data); err != nil {
		r.log.say("", "The result of an earlier run that was cut off could not be saved: %v", err)
	}
	if removed, err := Clean(ctx, r.Data, r.Engine); err != nil {
		return fmt.Errorf("machines of earlier runs could not be removed: %w", err)
	} else if removed > 0 {
		r.log.say("", "Removed %d virtual %s that an interrupted run left behind.", removed, phrase.Plural(removed, "machine", "machines"))
	}
	helper, err := guest.Install(filepath.Join(r.Data, "helper"))
	c.helper = helper
	return err
}

// finish waits for its turn and runs the steps.
func (r *runner) finish(ctx context.Context) error {
	ctx, end := context.WithCancelCause(ctx)
	var listening sync.WaitGroup
	listening.Go(func() { r.listen(ctx, end) })
	defer func() { end(nil); listening.Wait() }()
	err := r.waitOrHalt(ctx)
	if err == nil {
		r.turn = time.Now()
		go r.watchRoom(ctx, end)
		err = r.work(ctx)
	}
	var outcome *stopped
	if err != nil && !errors.As(err, &outcome) {
		return cause(ctx, err)
	}
	return err
}

// waitOrHalt waits until the run can begin, or until another version has failed
// and the recipe does not want the others.
func (r *runner) waitOrHalt(ctx context.Context) error {
	halted := r.common.halted
	if halted == nil {
		return r.wait(ctx)
	}
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)
	defer context.AfterFunc(halted, func() { end(context.Cause(halted)) })()
	if err := r.wait(ctx); err != nil {
		return cause(ctx, err)
	}
	if halted.Err() != nil {
		return context.Cause(halted)
	}
	return nil
}

// work copies the project while the machine starts, since neither needs the other.
// A run whose conditions can leave out every step first looks at the copy, because
// it may need no machine.
func (r *runner) work(ctx context.Context) (err error) {
	early := r.Step != "" || r.All || !slices.ContainsFunc(r.recipe.Steps, func(step recipe.Step) bool { return step.If != nil })
	var archive io.Reader
	var machine *booted
	defer func() {
		if problem := r.remove(ctx, machine); err == nil {
			err = problem
		} else if problem != nil {
			r.log.say("", "The virtual machine could not be removed, and the next cleanup tries again: %v", problem)
		}
	}()
	err = both(ctx, func(ctx context.Context) (err error) {
		archive, err = r.copy(ctx)
		return err
	}, func(ctx context.Context) (err error) {
		if err = r.images(ctx); err == nil && early {
			machine, err = r.boot(ctx)
		}
		return err
	})
	if err != nil {
		return err
	}
	// Without a step to run, there is no need for a machine.
	if any, err := r.choose(); err != nil || !any {
		return err
	}
	if machine != nil && time.Since(machine.ready) > maxIdle {
		// The copy took so long that the machine could end itself before the run.
		old := machine
		if machine = nil; r.remove(ctx, old) != nil {
			machine = old
			return errors.New("the virtual machine could not be replaced after a long wait for the copy of the project")
		}
	}
	if machine == nil {
		if machine, err = r.boot(ctx); err != nil {
			return err
		}
	}
	return r.inMachine(ctx, machine, archive)
}

// both does two things at the same time. When one fails, it stops the other one,
// waits for it and returns the first problem.
func both(ctx context.Context, one, other func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ended := make(chan error, 2)
	for _, do := range []func(context.Context) error{one, other} {
		go func() { ended <- do(ctx) }()
	}
	first := <-ended
	if first != nil {
		cancel()
	}
	if second := <-ended; first == nil {
		first = second
	}
	return first
}

// load finds and reads the recipe.
func (r *runner) load(ctx context.Context) error {
	if len(r.ID) != setLength || !wholeID.MatchString(r.ID) {
		return stop(Invalid, "%q is not the number of a run", r.ID)
	}
	project, err := source.FindRoot(r.Folder, recipe.FileName)
	if err != nil {
		return stop(Invalid, "%v", err)
	}
	r.result.Project = project
	say := func(format string, args ...any) { r.log.say("", format, args...) }
	// A branch or the staged changes can change during the run, so all files are
	// chosen now.
	tree, err := source.Open(ctx, project, r.Input)
	if errors.Is(err, source.ErrInput) {
		return stop(Invalid, "%v", err)
	}
	if err != nil {
		return err
	}
	r.common.tree = tree
	found, err := ready(ctx, project, r.Data, tree, r.Offline, say)
	var problems recipe.Problems
	if missing := new(stopped); errors.As(err, &missing) {
		return err
	}
	if errors.As(err, &problems) {
		r.result.Problems = problems
		return stop(Invalid, "the recipe has %d %s", len(problems), phrase.Plural(len(problems), "mistake", "mistakes"))
	}
	if errors.Is(err, source.ErrInput) {
		return stop(Invalid, "%v", err)
	}
	if err != nil {
		return err
	}
	r.use(found)
	if r.Step == "" {
		return nil
	}
	return HasStep(found, r.Step)
}

// HasStep checks the name of a step that a person chose.
func HasStep(from *recipe.Recipe, name string) error {
	names := make([]string, len(from.Steps))
	for i, step := range from.Steps {
		if names[i] = step.Name; step.Name == name {
			return nil
		}
	}
	return stop(Invalid, "the recipe has no step %q. It has: %s", name, strings.Join(names, "; "))
}

func (r *runner) use(recipe *recipe.Recipe) {
	r.recipe, r.result.Recipe, r.result.Image = recipe, recipe.Checksum(), recipe.Image
	r.result.MoreImages = nil
	for _, name := range recipe.MoreImages {
		r.result.MoreImages = append(r.result.MoreImages, UsedImage{Image: name})
	}
}

// Load reads the recipe in a project's root folder, with the parts that it uses.
// It reads only files of the project and parts that were downloaded before.
func Load(project, data string) (*recipe.Recipe, error) {
	return read(context.Background(), project, data, nil, withLock)
}

// Prepare is Load, and also downloads the parts that are missing. It does this
// only for a recipe without mistakes.
func Prepare(ctx context.Context, project, data string, input source.Input, offline bool, say func(format string, args ...any)) (*recipe.Recipe, error) {
	tree, err := source.Open(ctx, project, input)
	if err != nil {
		return nil, err
	}
	return ready(ctx, project, data, tree, offline, say)
}

// Parts reads the parts that a recipe names, and downloads what is missing.
func Parts(ctx context.Context, project, data string, say func(format string, args ...any)) ([]recipe.Part, error) {
	return prepare(ctx, project, data, nil, say, recipe.Parts)
}

func prepare[T any](ctx context.Context, project, data string, tree *source.Tree, say func(string, ...any), parse func([]byte, recipe.Reader) (T, error)) (T, error) {
	found, err := read(ctx, project, data, tree, parse)
	var missing *recipe.Missing
	if !errors.As(err, &missing) {
		return found, err
	}
	store := parts.NewStore(data)
	for i, origin := range missing.Parts {
		if slices.Contains(missing.Parts[:i], origin) {
			continue
		}
		say("Downloading the part %s from %s. This happens once.", origin.File, origin.Repository)
		if err := store.Fetch(ctx, origin); err != nil {
			return found, err
		}
	}
	return read(ctx, project, data, tree, parse)
}

// read takes the recipe from the project's folder, or from the chosen commit.
func read[T any](ctx context.Context, project, data string, tree *source.Tree, parse func([]byte, recipe.Reader) (T, error)) (found T, err error) {
	root, err := os.OpenRoot(project)
	if err != nil {
		return found, err
	}
	defer root.Close()
	reader := &reader{root: root, store: parts.NewStore(data)}
	if tree != nil && tree.Input != (source.Input{}) {
		reader.chosen = func(name string) ([]byte, error) { return tree.Read(ctx, name) }
	}
	content, err := reader.File(recipe.FileName)
	if err != nil && reader.chosen != nil {
		return found, fmt.Errorf("%w: %s cannot be read, because %w", source.ErrInput, recipe.FileName, err)
	}
	if err != nil {
		return found, fmt.Errorf("%s cannot be read: %w", recipe.FileName, err)
	}
	return parse(content, reader)
}

// reader finds the files that make up a recipe.
type reader struct {
	root   *os.Root
	store  *parts.Store
	chosen func(name string) ([]byte, error) // For a commit or the staged changes.
}

func (r *reader) Stored(origin recipe.Origin) ([]byte, error) { return r.store.Read(origin) }

func (r *reader) File(name string) ([]byte, error) {
	if r.chosen != nil {
		return r.chosen(name)
	}
	// Opening a pipe would otherwise wait for someone to write into it.
	file, err := r.root.OpenFile(filepath.FromSlash(name), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		// The library has no value to compare this error with.
		if strings.Contains(err.Error(), "path escapes") {
			return nil, errors.New("it is a link that leaves the project. Use a copy, or a relative link inside the project")
		}
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("it is not a file")
	}
	return io.ReadAll(io.LimitReader(file, 1<<20))
}

// allowed refuses a recipe that asks for more than half of the memory or for
// more processors than there are.
func (r *runner) allowed(ctx context.Context) error {
	capacity, err := r.Engine.Capacity(ctx)
	if err != nil {
		return err
	}
	limits := &r.recipe.Limits
	if limits.CPUs > capacity.CPUs {
		if limits.CPUs != recipe.DefaultLimits.CPUs {
			return stop(Refused, "the recipe asks for %d processors, and this computer has %d", limits.CPUs, capacity.CPUs)
		}
		limits.CPUs = capacity.CPUs
	}
	r.most = capacity.Memory / 2
	if most := r.most; limits.Memory > most {
		return stop(Refused, "the recipe needs %d MB of memory. Harbour gives a run at most half of this computer's memory, which is %d MB", limits.Memory>>20, most>>20)
	}
	return nil
}

// copy takes the fixed copy of the project that the whole run uses. The first
// version that has its turn takes it for all.
func (r *runner) copy(ctx context.Context) (io.Reader, error) {
	c := r.common
	c.copying.Lock()
	defer c.copying.Unlock()
	if c.archive == nil && c.err == nil {
		var known *source.Known
		var archive *os.File
		var copied *source.Copy
		err := both(ctx, func(ctx context.Context) (err error) {
			if known, err = c.tree.Secrets(ctx); err != nil {
				err = fmt.Errorf("the files that look like secrets could not be read: %w", err)
			}
			return err
		}, func(ctx context.Context) (err error) {
			archive, copied, err = r.archive(ctx)
			return err
		})
		if err != nil && archive != nil {
			archive.Close()
			archive = nil
		}
		if err != nil && ctx.Err() != nil {
			return nil, err // Only this version was stopped, so another one takes the copy.
		}
		c.archive, c.source, c.err = archive, copied, err
		if err == nil {
			c.known, c.secrets = known, logsafe.NewSecrets(known.Values)
		}
	}
	if c.err != nil {
		return nil, c.err
	}
	r.log.hide(c.secrets)
	r.result.Source = c.source
	copied := r.result.Source
	what := "with uncommitted changes"
	if r.Input != (source.Input{}) {
		what = "from " + c.tree.String()
	}
	r.log.say("", "Copied %d %s, %s.", copied.Files, phrase.Plural(copied.Files, "file", "files"), what)
	if len(copied.Alike) > 0 {
		r.log.say("", "These names differ only in the case of their letters, and a Mac usually stores them as one file: %s", some(copied.Alike))
	}
	if copied.Sparse > 0 {
		r.log.say("", "The sparse checkout of the project leaves out %d %s, so the machine does not have them.", copied.Sparse, phrase.Plural(copied.Sparse, "file", "files"))
	}
	if copied.Commits > 0 {
		r.log.say("", "Copied the Git history with %d %s.", copied.Commits, phrase.Plural(copied.Commits, "commit", "commits"))
	}
	if len(copied.OldSecrets) > 0 {
		r.log.say("", "The Git history has files that look like secrets, and every step can read them: %s", some(copied.OldSecrets))
	}
	if len(copied.Secrets) > 0 {
		r.log.say("", "Left out files that look like secrets: %s", some(copied.Secrets))
	}
	if known := c.known; known.Files > 0 {
		r.log.say("", "The values in %d %s are hidden in the log and the test results.", known.Files, phrase.Plural(known.Files, "file that looks like a secret", "files that look like secrets"))
	}
	if len(c.known.Unread) > 0 {
		r.log.say("", "These files could not be read, so their values are not hidden: %s", some(c.known.Unread))
	}
	if c.known.More {
		r.log.say("", "The project has too many secret values, so some of them are not hidden.")
	}
	if len(copied.Folders) > 0 {
		r.log.say("", "Left out repositories inside the project: %s", some(copied.Folders))
	}
	return c.open()
}

func (r *runner) archive(ctx context.Context) (*os.File, *source.Copy, error) {
	archive, err := os.CreateTemp(r.result.Folder, "source-*.tar")
	if err != nil {
		return nil, nil, err
	}
	// The open file stays readable, and nothing is left behind.
	if err := os.Remove(archive.Name()); err != nil {
		archive.Close()
		return nil, nil, err
	}
	copied, err := r.common.tree.Write(ctx, archive, r.recipe.History)
	if err == nil {
		return archive, copied, nil
	}
	archive.Close()
	if ctx.Err() != nil {
		return nil, nil, err
	}
	if errors.Is(err, source.ErrHistory) || errors.Is(err, source.ErrInput) {
		return nil, nil, stop(Invalid, "%v", err)
	}
	return nil, nil, fmt.Errorf("the project could not be copied: %w", err)
}

// booted is a machine that has started.
type booted struct {
	engine.Machine
	ready time.Time
	left  time.Duration // For the rest of its preparation.
}

// boot starts the machine of the run.
func (r *runner) boot(ctx context.Context) (*booted, error) {
	limits, began := r.recipe.Limits, time.Now()
	r.doors = min(r.recipe.Width(), limits.CPUs)
	ctx, cancel := context.WithTimeoutCause(ctx, setupTime, errLateMachine)
	defer cancel()
	machine, err := r.Engine.Start(ctx, engine.Spec{
		ID:     r.result.ID,
		Image:  r.recipe.Exact(r.recipe.Image),
		CPUs:   limits.CPUs,
		Memory: limits.Memory,
		Time:   limits.Time + graceTime,
		Helper: r.common.helper,
		Doors:  r.doors,
	})
	if err != nil {
		return nil, cause(ctx, err)
	}
	return &booted{machine, time.Now(), setupTime - time.Since(began)}, nil
}

// remove ends a machine, if there is one. This must also work after a
// cancellation.
func (r *runner) remove(ctx context.Context, machine *booted) error {
	if machine == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), removeTime)
	defer cancel()
	if err := machine.Destroy(ctx); err != nil {
		return fmt.Errorf("the virtual machine could not be removed: %w", err)
	}
	return nil
}

func (r *runner) inMachine(ctx context.Context, machine *booted, archive io.Reader) error {
	limits := r.recipe.Limits
	setup, cancelSetup := context.WithTimeoutCause(ctx, machine.left, errLateMachine)
	defer cancelSetup()
	// The first step gets the first door. Unless old reports have to be removed
	// before, this does not depend on the files, so it opens in the meantime.
	var early *relay
	first := slices.IndexFunc(r.result.Steps, func(step StepResult) bool { return step.Reason == "" })
	if len(r.recipe.Steps[first].Reports) == 0 {
		early = startRelay(ctx, machine, place{}, nil)
		defer early.close()
	}
	if err := r.addTools(setup, machine); err != nil {
		return err
	}
	if err := r.inside(setup, machine, archive, "unpack", work, fmt.Sprint(stepUser), home); err != nil {
		return err
	}
	cancelSetup()

	timed, cancelTimed := context.WithTimeoutCause(ctx, limits.Time, stop(Exceeded, "the run took longer than its limit of %s", limits.Time))
	defer cancelTimed()
	limited, exceed := context.WithCancelCause(timed)
	defer exceed(nil)
	go r.watchDisk(limited, machine, exceed)

	return r.steps(limited, machine, early)
}

// watchDisk ends the run when the machine's disk grows past its limit.
func (r *runner) watchDisk(ctx context.Context, machine engine.Machine, exceed context.CancelCauseFunc) {
	limit, noted := r.recipe.Limits.Disk, int64(0)
	ticker := time.NewTicker(diskEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			used, err := machine.Disk()
			if err != nil {
				continue
			}
			if used > limit {
				exceed(stop(Exceeded, "the run used more than its disk limit of %d MB", limit>>20))
				return
			}
			// Space that is used is no longer free, so it must not count twice. If
			// this fails, others wait longer than they have to.
			if used >= noted+diskNote && r.promise(limit-used) == nil {
				noted = used
			}
		}
	}
}

// inside runs one of the helper's own commands as root.
func (r *runner) inside(ctx context.Context, machine engine.Machine, in io.Reader, args ...string) error {
	return r.insideAs(ctx, machine, 0, in, args...)
}

func (r *runner) insideAs(ctx context.Context, machine engine.Machine, user int, in io.Reader, args ...string) error {
	return r.command(ctx, machine, engine.Command{Args: args, User: user, Stdin: in, Stdout: io.Discard})
}

// command runs one of the helper's own commands.
func (r *runner) command(ctx context.Context, machine engine.Machine, command engine.Command) error {
	var problems strings.Builder
	command.Args, command.Stderr = append([]string{engine.HelperPath}, command.Args...), &problems
	code, err := machine.Exec(ctx, command)
	if err != nil {
		return cause(ctx, err)
	}
	if code != 0 {
		return fmt.Errorf("the virtual machine could not be prepared: %s", strings.TrimSpace(problems.String()))
	}
	return nil
}

// cause prefers the reason why a context ended over the error that followed.
func cause(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

func some(names []string) string {
	const most = 5
	if len(names) <= most {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), len(names)-most)
}
