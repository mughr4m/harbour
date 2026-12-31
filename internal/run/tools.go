// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
)

const (
	toolsFolder = "tools"
	toolsFormat = "1-"                // Changes when the helper packs a tool in another way.
	toolsAge    = 30 * 24 * time.Hour // A packed tool or helper that no run used for this time is removed.
	toolsEnd    = ".tar"
)

// UsedImage is the image of one more tool in a machine.
type UsedImage struct {
	Image    string `json:"image"`
	Checksum string `json:"checksum,omitempty"`
}

// images makes the image of the machine and those of the other tools available.
func (r *runner) images(ctx context.Context) error {
	names := append([]string{r.recipe.Image}, r.recipe.MoreImages...)
	found, problems := make([]engine.Image, len(names)), make([]error, len(names))
	var group sync.WaitGroup
	for i, name := range names {
		group.Go(func() { found[i], problems[i] = r.image(ctx, name) })
	}
	group.Wait()
	if err := errors.Join(problems...); err != nil {
		return err
	}
	r.result.ImageChecksum = found[0].Checksum
	for i, name := range r.recipe.MoreImages {
		file, err := r.pack(ctx, name, found[i+1].Checksum)
		if err != nil {
			return fmt.Errorf("the tool of %s could not be prepared: %w", name, err)
		}
		r.result.MoreImages[i].Checksum = found[i+1].Checksum
		r.tools = append(r.tools, file)
	}
	r.env = joinEnv(found[0], found[1:])
	// Without these, the image decides how dates and sorted names look.
	for name, value := range map[string]string{"TZ": "UTC", "LANG": "C.UTF-8"} {
		if _, set := found[0].Env[name]; !set && r.env[name] == "" {
			r.env[name] = value
		}
	}
	r.result.Environment = r.environmentOf(found)
	return nil
}

// image describes an image, and downloads it if it is missing. There is one
// download at a time, because the versions of a set often need the same one.
func (r *runner) image(ctx context.Context, name string) (engine.Image, error) {
	exact := r.recipe.Exact(name)
	if r.seen != nil && name == r.recipe.Image && r.result.Waited == 0 {
		return *r.seen, sameContent(exact, *r.seen)
	}
	image, err := r.Engine.Image(ctx, exact)
	if errors.Is(err, engine.ErrNoImage) {
		r.common.images.Lock()
		defer r.common.images.Unlock()
		image, err = r.Engine.Image(ctx, exact)
	}
	if errors.Is(err, engine.ErrNoImage) && r.Offline {
		return image, absent([]string{"the image " + name}) // It was removed after the start.
	}
	if errors.Is(err, engine.ErrNoImage) {
		r.log.say("", "Downloading %s. This happens once.", name)
		image, err = download(ctx, r.Engine, exact)
		var wrong *engine.ProcessorError
		if errors.As(err, &wrong) {
			return image, stop(Refused, "%v", wrong)
		}
		return image, err
	}
	if err != nil {
		return image, err
	}
	return image, sameContent(exact, image)
}

// joinEnv returns the variables that a machine needs for the tools of other
// images. The first image that sets a variable decides its value.
func joinEnv(base engine.Image, others []engine.Image) map[string]string {
	env := map[string]string{}
	places := strings.Split(base.Env["PATH"], ":")
	for _, other := range others {
		for name, value := range other.Env {
			_, known := base.Env[name]
			if _, set := env[name]; !known && !set {
				env[name] = value
			}
		}
		var more []string
		for _, place := range strings.Split(other.Env["PATH"], ":") {
			if place != "" && !slices.Contains(places, place) {
				more = append(more, place)
			}
		}
		if len(more) > 0 {
			places = append(more, places...)
			env["PATH"] = strings.Join(places, ":")
		}
	}
	return env
}

// pack takes the tool out of an image and keeps it in a file for later runs. It
// uses a machine without a network, because only a machine reads an image.
func (r *runner) pack(ctx context.Context, name, checksum string) (string, error) {
	folder := filepath.Join(r.Data, toolsFolder)
	file := filepath.Join(folder, toolsFormat+unusual.ReplaceAllString(checksum, "-")+toolsEnd)
	// Another version of the set can be busy with the same tool.
	r.common.packing.Lock()
	defer r.common.packing.Unlock()
	now := time.Now()
	if err := os.Chtimes(file, now, now); err == nil {
		return file, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	r.log.say("", "Preparing the tool of %s. This happens once.", name)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	out, err := os.CreateTemp(folder, ".tool-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(out.Name()) // It has another name after a success.
	defer out.Close()
	limits := r.recipe.Limits
	ctx, cancel := context.WithTimeoutCause(ctx, setupTime, errors.New("this took too long"))
	defer cancel()
	// It has the number of the run, so the usual cleanup finds it.
	machine, err := r.Engine.Start(ctx, engine.Spec{
		ID: r.result.ID, Image: r.recipe.Exact(name), CPUs: limits.CPUs, Memory: limits.Memory, Time: graceTime, Helper: r.common.helper,
	})
	if err != nil {
		return "", cause(ctx, err)
	}
	err = r.command(ctx, machine, engine.Command{Args: []string{"pack", "/"}, Stdout: &limited{out: out, left: limits.Disk}})
	remove, cancelRemove := context.WithTimeout(context.WithoutCancel(ctx), removeTime)
	defer cancelRemove()
	if err := errors.Join(err, machine.Destroy(remove), out.Close()); err != nil {
		return "", err
	}
	return file, os.Rename(out.Name(), file)
}

// limited fails when a machine sends more than expected.
type limited struct {
	out  io.Writer
	left int64
}

func (l *limited) Write(data []byte) (int, error) {
	if l.left -= int64(len(data)); l.left < 0 {
		return 0, errors.New("it is larger than the disk limit of the run")
	}
	return l.out.Write(data)
}

// addTools puts the other tools into the machine of the run.
func (r *runner) addTools(ctx context.Context, machine engine.Machine) error {
	for i, name := range r.tools {
		file, err := os.Open(name)
		if err != nil {
			return err
		}
		err = r.inside(ctx, machine, file, "add", "/")
		file.Close()
		if err != nil {
			return fmt.Errorf("the tool of %s could not be added: %w", r.recipe.MoreImages[i], err)
		}
	}
	return nil
}

// expireTools removes packed tools that no run has used for a long time, and the
// unfinished files of runs that were cut off.
func expireTools(data string, now time.Time) error {
	folder := filepath.Join(data, toolsFolder)
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var problems []error
	for _, entry := range entries {
		age := toolsAge
		if !strings.HasSuffix(entry.Name(), toolsEnd) {
			age = 24 * time.Hour
		}
		info, err := entry.Info()
		if err != nil || now.Sub(info.ModTime()) < age {
			continue
		}
		if err := os.Remove(filepath.Join(folder, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}
