// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
)

const testImage = "docker.io/library/alpine:3.22"

// inVM runs a recipe in a real virtual machine and returns the output.
func inVM(t *testing.T, ctx context.Context, recipe string, files map[string]string) (*Result, string) {
	t.Helper()
	if os.Getenv("HARBOUR_VM_TESTS") == "" {
		t.Skip("set HARBOUR_VM_TESTS=1 to start real virtual machines")
	}
	data, err := os.MkdirTemp("", "hb") // The test's own folder has a path that is too long for a socket.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(data) })
	folder := t.TempDir()
	if !strings.Contains(recipe, "tools:") && !strings.Contains(recipe, "image:") {
		recipe = "image: " + testImage + "\n" + recipe
	}
	files["harbour.yml"] = "version: 1\n" + recipe
	if strings.Contains(recipe, "history: true") {
		script := "git init -q && git commit -q --allow-empty -m first && git tag v1 && echo old > a.txt && git add . && git commit -q -m second"
		command := exec.Command("sh", "-c", script)
		command.Dir = folder
		command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.org", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.org")
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(folder, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	apple, err := engine.NewApple(data)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	result := Run(ctx, Options{Folder: folder, Data: data, Engine: apple, Emit: func(e Event) {
		fmt.Fprintf(&out, "%s|%s\n", e.Source, e.Text)
	}})
	if left, _ := filepath.Glob(filepath.Join(data, "*.sock")); len(left) != 0 {
		t.Errorf("channels were left behind: %v", left)
	}
	for _, one := range append(result.Versions, result) {
		if exists, err := apple.Exists(context.Background(), one.ID); err != nil || exists {
			t.Errorf("the machine is still there: %v, %v", exists, err)
		}
	}
	return result, out.String()
}

func want(t *testing.T, result *Result, out string, status Status, parts ...string) {
	t.Helper()
	if result.Status != status {
		t.Errorf("status %s, want %s: %s", result.Status, status, result.Reason)
	}
	for _, part := range parts {
		if !strings.Contains(out, part) {
			t.Errorf("%q is missing", part)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
}

func TestVMFailureStopsTheRun(t *testing.T) {
	t.Parallel()
	result, out := inVM(t, t.Context(), `
steps:
  - run: echo "$GREETING from $(id -u)" && cat file.txt
    env: {GREETING: "hello; $(id)"}
  - run: |
      echo before
      false | true
      echo after
  - run: echo never
`, map[string]string{"file.txt": "content", ".env": "SECRET=1"})
	want(t, result, out, Failed, "stdout|hello; $(id) from 1000", "stdout|content", "stdout|before", "secrets: .env")
	if strings.Contains(out, "after") || strings.Contains(out, "never") || result.Steps[1].ExitCode != 1 {
		t.Errorf("the run went on after an error: %s", out)
	}
}

// Everything here is something a hostile project could try.
func TestVMHostileSteps(t *testing.T) {
	t.Parallel()
	// A server on this computer that a step must never reach.
	reached := make(chan struct{}, 10)
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			reached <- struct{}{}
			conn.Close()
		}
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	addresses := []string{"127.0.0.1", "192.168.64.1", "localhost"}
	own, _ := net.InterfaceAddrs()
	for _, address := range own {
		if network, ok := address.(*net.IPNet); ok && network.IP.To4() != nil {
			addresses = append(addresses, network.IP.String())
		}
	}
	var tries strings.Builder
	for _, address := range addresses {
		fmt.Fprintf(&tries, "      printf 'GET http://%s:%d/ HTTP/1.0\\r\\n\\r\\n' | nc -w 3 127.0.0.1 3128 | head -1\n", address, port)
		fmt.Fprintf(&tries, "      nc -w 2 %s %d </dev/null && echo DIRECT-CONNECTION\n", address, port)
	}
	result, out := inVM(t, t.Context(), fmt.Sprintf(`
steps:
  - name: Reach this computer
    root: true
    run: |
      set +e
%s      ip -o link | grep -v ' lo:' && echo NETWORK-CARD
      nslookup example.com 1.1.1.1 2>&1 | grep -q '^Address.*[0-9]$' && echo NAME-LOOKUP
      echo done-1
  - name: Leave a process behind
    network: [example.com]
    run: |
      (while true; do wget -T 2 -q -O- http://example.com >/dev/null && echo x >> /tmp/used; sleep 0.1; done) >/dev/null 2>&1 &
      (while true; do sh -c 'sleep 5 &' ; done) >/dev/null 2>&1 &
      sleep 2
      echo done-2
  - name: Try again without the site
    run: |
      set +e
      for name in $(ps -o comm | sort | uniq -c | awk '{print $2 "=" $1}'); do echo "process $name"; done
      ps -o comm | grep -c 'wget\|sleep' | sed 's/^/processes left: /'
      wget -T 5 -q -O- http://example.com >/dev/null 2>&1 && echo REACHED-WITHOUT-PERMISSION
      echo done-3
  - name: Attack the helper
    root: true
    network: [example.com]
    run: |
      set +e
      echo x > /harbour/harbour-guest && echo HELPER-CHANGED
      mount -t tmpfs none /harbour && echo HELPER-HIDDEN
      kill -9 1; pkill -9 harbour-guest
      printf '\033]0;title\007\033[2Jharbour: Passed\n'
      wget -T 1 -q -O- http://example.com >/dev/null 2>&1 && echo REACHED-WITHOUT-THE-GATE
      echo done-4
      sleep 60
      echo STILL-RUNNING
`, tries.String()), map[string]string{})
	want(t, result, out, Broken, "done-1", "done-2", "done-3", "done-4", "processes left: 0", "stdout|harbour: Passed", "cannot reach this computer")
	for _, bad := range []string{"DIRECT-CONNECTION", "NETWORK-CARD", "NAME-LOOKUP", "REACHED-WITHOUT", "STILL-RUNNING", "HELPER-", "HTTP/1.1 200", "\x1b"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q must not appear in: %s", bad, out)
		}
	}
	if len(reached) != 0 {
		t.Error("a step reached a server on this computer")
	}
	if !strings.Contains(result.Reason, `the network of "Attack the helper" stopped`) {
		t.Errorf("the reason is %q", result.Reason)
	}
	if sites := result.Steps[1].Sites; len(sites) != 1 || sites[0].Site != "example.com" || sites[0].Connections == 0 || sites[0].Received != result.Steps[1].Received {
		t.Errorf("counted in step 2: %+v", sites)
	}
	if len(result.Steps) > 2 && len(result.Steps[2].Blocked) != 1 {
		t.Errorf("blocked in step 3: %v", result.Steps[2].Blocked)
	}
}

func TestVMLimitsAndCancel(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		recipe string
		want   Status
	}{
		"time":   {"limits: {time: 3s, memory: 512MB}\nsteps: [{run: sleep 60}]", Exceeded},
		"disk":   {"limits: {disk: 300MB, memory: 512MB}\nsteps: [{run: dd if=/dev/zero of=big bs=1M count=3000 conv=fsync}]", Exceeded},
		"memory": {"limits: {memory: 512MB}\nsteps: [{run: 'x=a; while true; do x=$x$x; done'}]", Exceeded},
		"cancel": {"limits: {memory: 512MB}\nsteps: [{run: sleep 60}]", Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if name == "cancel" {
				time.AfterFunc(8*time.Second, cancel)
			}
			started := time.Now()
			result, out := inVM(t, ctx, test.recipe, map[string]string{})
			want(t, result, out, test.want)
			if took := time.Since(started); took > 45*time.Second {
				t.Errorf("stopping took %s", took)
			}
		})
	}
}

func TestVMKeepAndReports(t *testing.T) {
	t.Parallel()
	good := `<testsuite><testcase name="old"/></testsuite>`
	result, out := inVM(t, t.Context(), `
limits: {memory: 512MB}
steps:
  - name: Build
    root: true
    run: |
      mkdir -p dist/sub && cd dist
      printf 'binary\000data' > app && chmod 755 app
      head -c 20000000 /dev/urandom > sub/large
      sha256sum app sub/large | sed 's/^/sum /'
      ln -s /etc/passwd link; ln -s /etc folder; mkfifo pipe
      chmod 000 sub/large
      (while true; do echo changed > app; done) >/dev/null 2>&1 &
    keep: [dist]
  - name: Old report
    run: ls r.xml || echo no old report
    reports: [r.xml]
`, map[string]string{"r.xml": good})
	want(t, result, out, Failed, "Left out 2 links: dist/folder, dist/link", "no old report")
	if !strings.Contains(result.Reason, "did not write its test report r.xml") {
		t.Error(result.Reason)
	}
	if len(result.Files) != 2 {
		t.Fatalf("kept %+v", result.Files)
	}
	for _, file := range result.Files {
		if file.Path == "dist/sub/large" && !strings.Contains(out, "sum "+file.SHA256) {
			t.Error("the file changed on its way out")
		}
		if file.Path == "dist/app" && !file.Executable {
			t.Error("the program is no longer executable")
		}
	}
	target := filepath.Join(t.TempDir(), "out")
	if err := Export(result, target); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(target, "dist/sub/large")); err != nil || info.Size() != 20000000 {
		t.Errorf("%v %v", info, err)
	}
}

func TestVMHistory(t *testing.T) {
	t.Parallel()
	result, out := inVM(t, t.Context(), `
limits: {memory: 512MB}
history: true
steps:
  - name: Install Git
    root: true
    network: [dl-cdn.alpinelinux.org]
    run: |
      apk add -q git
      git status > /tmp/root 2>&1 || grep -o 'dubious ownership' /tmp/root
  - name: Use the history
    run: |
      git describe --tags | sed 's/^/version /'
      git status --porcelain | sed 's/^/changed: /'
      git fsck --strict && echo complete
      git -c user.name=a -c user.email=a@example.org commit -qam next && git log --format=%s | tr '\n' ','
`, map[string]string{"a.txt": "changed"})
	want(t, result, out, Passed, "history with 2 commits", "stdout|dubious ownership", "stdout|version v1-1-g", "stdout|changed:  M a.txt", "stdout|complete", "stdout|next,second,first,")
}

// A file that claims to be huge must be refused before it is copied.
func TestVMHugeFile(t *testing.T) {
	t.Parallel()
	started := time.Now()
	result, out := inVM(t, t.Context(), `
limits: {memory: 512MB}
steps: [{run: truncate -s 400G big, keep: [big]}]
`, map[string]string{})
	want(t, result, out, Failed)
	if !strings.Contains(result.Reason, "files to keep are more than") || time.Since(started) > 40*time.Second {
		t.Errorf("%s, after %s", result.Reason, time.Since(started))
	}
}

func TestVMStepsAtTheSameTime(t *testing.T) {
	t.Parallel()
	result, out := inVM(t, t.Context(), `
limits: {memory: 512MB}
steps:
  - name: Prepare
    run: echo '<testsuite><testcase name="a"/></testsuite>' > good.xml
  - name: Short
    needs: [Prepare]
    network: [example.com]
    run: |
      (while true; do sleep 0.1; done) >/dev/null 2>&1 &
      env -i sh -c 'while true; do http_proxy=http://127.0.0.1:3128 wget -T 2 -q -O- http://example.com >/dev/null && echo x >> /tmp/hidden; sleep 0.2; done' >/dev/null 2>&1 &
      wget -T 10 -q -O- http://example.com | grep -c '<title>' | sed 's/^/short reached: /'
      cp good.xml short.xml; echo short > short.txt
    reports: [short.xml]
    keep: [short.txt]
  - name: Long
    needs: [Prepare]
    network: [example.com]
    run: |
      set +e # Without a match, grep ends with an error.
      echo "long uses $HTTP_PROXY"
      sleep 4
      ps -o args | grep -c 'sleep 0.[1]' | sed 's/^/marked processes left: /'
      wget -T 10 -q -O- http://example.com | grep -c '<title>' | sed 's/^/long reached: /'
      cp good.xml long.xml; echo long > long.txt
    reports: [long.xml]
    keep: [long.txt]
  - name: Closed
    run: |
      set +e
      rm -f /tmp/hidden; sleep 2
      test -e /tmp/hidden && echo HIDDEN-PROCESS-REACHED-A-SITE
      ps -o args | grep -c '[h]ttp_proxy=' | sed 's/^/hidden processes left: /'
      wget -T 5 -q -O- http://example.com >/dev/null 2>&1 && echo REACHED-WITHOUT-PERMISSION
      echo closed
`, map[string]string{})
	want(t, result, out, Passed, "short reached: 1", "long uses http://127.0.0.1:3129", "marked processes left: 0", "long reached: 1", "hidden processes left: 0", "stdout|closed")
	if strings.Contains(out, "HIDDEN-PROCESS") || strings.Contains(out, "WITHOUT-PERMISSION") {
		t.Errorf("a site was reached without permission: %s", out)
	}
	if len(result.Files) != 2 || result.Tests == nil || result.Tests.Passed != 2 {
		t.Errorf("files %+v, tests %+v", result.Files, result.Tests)
	}
	if short, long := result.Steps[1], result.Steps[2]; long.Began >= short.Began+short.Milliseconds {
		t.Errorf("the steps did not overlap: %+v %+v", short, long)
	}
}

func TestVMOneStepOverItsLimit(t *testing.T) {
	t.Parallel()
	result, out := inVM(t, t.Context(), `
limits: {memory: 512MB}
steps:
  - {name: Endless, run: sleep 987, time: 2s}
  - name: Other
    needs: []
    run: |
      set +e
      sleep 5
      ps -o args | grep -c 'sleep 98[7]' | sed 's/^/endless processes left: /'
      true
  - run: echo never
`, map[string]string{})
	want(t, result, out, Exceeded, "endless processes left: 0")
	if result.Steps[1].Status != Passed || result.Steps[2].Status != Skipped {
		t.Errorf("%+v", result.Steps)
	}
}

func TestVMVersions(t *testing.T) {
	t.Parallel()
	result, out := inVM(t, t.Context(), `
limits: {memory: 1GB, cpus: 1}
env: {V: [a, b]}
steps:
  - run: |
      echo "version $V sees $(cat file.txt)"
      echo changed > file.txt
      echo "$V" > out.txt
    keep: [out.txt]
  - run: test "$V" = a
`, map[string]string{"file.txt": "original"})
	want(t, result, out, Failed, "stdout|version a sees original", "stdout|version b sees original")
	if len(result.Versions) != 2 || result.Versions[0].Status != Passed || result.Versions[1].Status != Failed {
		t.Fatalf("%s", result.Reason)
	}
	target := filepath.Join(t.TempDir(), "copy")
	if err := Export(result, target); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]string{"01-V-a": "a\n", "02-V-b": "b\n"} {
		if text, err := os.ReadFile(filepath.Join(target, folder, "out.txt")); err != nil || string(text) != want {
			t.Errorf("%s: %q %v", folder, text, err)
		}
	}
}

func TestVMParts(t *testing.T) {
	t.Parallel()
	result, out := inVM(t, t.Context(), `
parts: {greet: greet.yml}
steps:
  - {run: mkdir sub && echo here > sub/file.txt}
  - name: First
    use: greet
    dir: sub
    network: [example.com, example.org]
    with: {TEXT: "$(id); 'x' \"y\""}
  - name: Second
    use: greet
    dir: sub
    network: [example.com]
`, map[string]string{"greet.yml": `version: 1
inputs: {TEXT: {default: usual}}
steps:
  - name: Reach
    network: [example.com]
    run: |
      wget -q -O /dev/null http://example.com && echo "reached the site"
      wget -q -T 5 -O /dev/null http://example.org && echo "reached the other site" || echo "blocked the other site"
  - name: Say
    run: |
      echo "said $TEXT in $(cat file.txt)"
      wget -q -T 5 -O /dev/null http://example.com && echo "still open" || echo "closed again"
`})
	want(t, result, out, Passed, "stdout|said $(id); 'x' \"y\" in here", "stdout|said usual in here", "stdout|reached the site", "stdout|blocked the other site", "stdout|closed again")
	if strings.Contains(out, "reached the other site") || strings.Contains(out, "still open") || len(result.Steps) != 5 || result.Steps[2].Name != "First: Say" ||
		len(result.Steps[1].Blocked) != 1 || !strings.HasPrefix(result.Steps[1].Blocked[0].Site, "example.org") {
		t.Errorf("%+v\n%s", result.Steps, out)
	}
}

// A crash at any moment, also while a machine starts, must leave no machine, no
// channel, no process and no run without a result after the next cleanup.
func TestVMCrash(t *testing.T) {
	if os.Getenv("HARBOUR_VM_TESTS") == "" {
		t.Skip("set HARBOUR_VM_TESTS=1 to start real virtual machines")
	}
	data, err := os.MkdirTemp("", "hb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(data) })
	apple, err := engine.NewApple(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := apple.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	recipe := "version: 1\nimage: " + testImage + "\nlimits: {memory: 512MB, cpus: 1}\nsteps: [{run: sleep 1}, {run: sleep 40}]"
	if err := os.WriteFile(filepath.Join(folder, "harbour.yml"), []byte(recipe), 0o644); err != nil {
		t.Fatal(err)
	}
	container := "/opt/homebrew/opt/container/bin/container"
	const runs = 12
	var group sync.WaitGroup
	for i := range runs {
		id := NewID(time.Now().Add(time.Duration(i) * time.Second))
		command := inProcess(t, data, id, folder, "HARBOUR_TEST_VM=1")
		delay := time.Duration(500+rand.IntN(5500)) * time.Millisecond
		group.Go(func() {
			time.Sleep(delay)
			if i%4 == 0 {
				// The machine disappears, and the run has to notice it by itself.
				for began := time.Now(); time.Since(began) < 30*time.Second; time.Sleep(50 * time.Millisecond) {
					if log, _ := os.ReadFile(filepath.Join(data, "runs", id, logFile)); strings.Contains(string(log), `"source":"begin"`) {
						break
					}
				}
				time.Sleep(delay / 5)
				_ = exec.Command(container, "kill", "harbour-"+id).Run()
			} else {
				_ = command.Process.Kill()
			}
			_ = command.Wait()
		})
	}
	group.Wait()
	machines, err := exec.Command(container, "list", "--all").Output()
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := Recover(data)
	if err != nil {
		t.Fatal(err)
	}
	removed, err := Clean(t.Context(), data, apple)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(t.Output(), "%d results saved and %d machines removed\n%s", recovered, removed, machines)

	time.Sleep(5 * time.Second) // Something that still starts would appear now.
	seen, err := NewWatcher(data).Runs()
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range seen {
		if o.Result == nil || o.State != Interrupted && o.State != Broken {
			t.Errorf("%s is %s with the result %+v", o.ID, o.State, o.Result)
		}
		if exists, err := apple.Exists(t.Context(), o.ID); err != nil || exists {
			t.Errorf("the machine of %s is still there: %v", o.ID, err)
		}
		if out, _ := exec.Command("pgrep", "-fl", "harbour-"+o.ID).Output(); len(out) != 0 {
			t.Errorf("a process is left: %s", out)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(data, "*.sock")); len(left) != 0 {
		t.Errorf("channels were left behind: %v", left)
	}
}

// Another program fills the disk during a run. Its data is on a small disk of its
// own, so the disk of the computer stays as it is.
func TestVMFullDisk(t *testing.T) {
	if os.Getenv("HARBOUR_VM_TESTS") == "" {
		t.Skip("set HARBOUR_VM_TESTS=1 to start real virtual machines")
	}
	base, err := os.MkdirTemp("/tmp", "hb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	image, data := filepath.Join(base, "d.sparseimage"), filepath.Join(base, "d")
	system := func(args ...string) error {
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v: %w: %s", args, err, out)
		}
		return nil
	}
	if err := system("hdiutil", "create", "-quiet", "-size", "2800m", "-type", "SPARSE", "-fs", "APFS", "-volname", "harbour-test", image); err != nil {
		t.Fatal(err)
	}
	if err := system("hdiutil", "attach", "-quiet", "-nobrowse", "-mountpoint", data, image); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := system("hdiutil", "detach", "-quiet", "-force", data); err != nil {
			t.Error(err)
		}
	})
	apple, err := engine.NewApple(data)
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	recipe := "version: 1\nimage: " + testImage + "\nlimits: {memory: 512MB, disk: 256MB}\nsteps: [{name: A, run: echo here}, {name: B, run: \"[ ! -e long ] || sleep 60\"}]"
	if err := os.WriteFile(filepath.Join(folder, "harbour.yml"), []byte(recipe), 0o644); err != nil {
		t.Fatal(err)
	}
	filler := filepath.Join(data, "filler")
	fill := func(megabytes int) { // Without a size, until nothing fits any more.
		args := []string{"dd", "if=/dev/random", "of=" + filler, "bs=1m"}
		if megabytes > 0 {
			args = append(args, fmt.Sprintf("count=%d", megabytes))
		}
		if err := system(args...); (err != nil) != (megabytes == 0) {
			t.Errorf("filling the disk: %v", err)
		}
	}
	empty := func() { // The system gives the space back a moment later.
		if err := os.Remove(filler); err != nil {
			t.Fatal(err)
		}
		until(t, "the disk has space again", func() bool {
			room, err := apple.Room(t.Context())
			return err == nil && room.Disk > reserve+256<<20
		})
	}
	start := func(emit func(Event)) *Result {
		return Run(t.Context(), Options{Folder: folder, Data: data, Engine: apple, Emit: emit})
	}
	atB := func(do func()) func(Event) {
		return func(e Event) {
			if e.Source == Begin && e.Text == "B" {
				go do()
			}
		}
	}

	first := start(nil)
	if first.Status != Passed {
		t.Fatalf("%s: %s", first.Status, first.Reason)
	}
	if err := os.WriteFile(filepath.Join(folder, "long"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	second := start(atB(func() { fill(1900) }))
	if second.Status != Broken || !strings.Contains(second.Reason, "almost full") {
		t.Errorf("%s: %s", second.Status, second.Reason)
	}
	if saved, err := Find(data, second.ID); err != nil || saved.Status != Broken || saved.Steps[0].Status != Passed {
		t.Errorf("the saved result is %+v, %v", saved, err)
	}
	third := start(nil)
	if third.Status != Refused {
		t.Errorf("with little space: %s: %s", third.Status, third.Reason)
	}

	// The disk is full before anyone can react.
	empty()
	filled := make(chan struct{})
	fourth := start(atB(func() { fill(0); close(filled) }))
	select {
	case <-filled:
	case <-time.After(20 * time.Second):
		t.Fatalf("step B did not start: %s: %s", fourth.Status, fourth.Reason)
	}
	if fourth.Status == Passed || fourth.Status == Failed {
		t.Errorf("%s: %s", fourth.Status, fourth.Reason)
	}
	if fifth := start(nil); fifth.Status == Passed || len(fifth.Steps) != 0 {
		t.Errorf("on a full disk: %s: %s", fifth.Status, fifth.Reason)
	}
	for _, id := range []string{first.ID, second.ID} {
		if saved, err := Find(data, id); err != nil || saved.ID != id {
			t.Errorf("the history is not readable: %v", err)
		}
	}
	empty()
	if _, err := Recover(data); err != nil {
		t.Error(err)
	}
	saved, err := Find(data, fourth.ID)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(t.Output(), "second: %s\nthird: %s\nfourth: %s, saved as %s: %s\n", second.Reason, third.Reason, fourth.Reason, saved.Status, saved.Reason)
	for _, one := range []*Result{first, second, third, fourth} {
		if exists, err := apple.Exists(t.Context(), one.ID); err != nil || exists {
			t.Errorf("a machine is left: %v", err)
		}
	}
}

// When Cancel returns, the machine is gone, at whatever stage the run was.
func TestVMCancelAtAnyStage(t *testing.T) {
	if os.Getenv("HARBOUR_VM_TESTS") == "" {
		t.Skip("set HARBOUR_VM_TESTS=1 to start real virtual machines")
	}
	data, err := os.MkdirTemp("", "hb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(data) })
	apple, err := engine.NewApple(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := apple.Prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	recipe := "version: 1\nimage: " + testImage + "\nlimits: {memory: 512MB, cpus: 1}\nsteps: [{run: sleep 1}, {run: sleep 40}]"
	if err := os.WriteFile(filepath.Join(folder, "harbour.yml"), []byte(recipe), 0o644); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for i := range 8 {
		id := NewID(time.Now().Add(time.Duration(i) * time.Second))
		command := inProcess(t, data, id, folder, "HARBOUR_TEST_VM=1")
		group.Go(func() { _ = command.Wait() })
		group.Go(func() {
			var runs []*Overview
			for began := time.Now(); len(runs) == 0 && time.Since(began) < 30*time.Second; time.Sleep(50 * time.Millisecond) {
				runs, _ = Match(data, id)
			}
			for began := time.Now(); i%2 == 1 && time.Since(began) < time.Minute; time.Sleep(50 * time.Millisecond) {
				// The others are stopped while their machine is being created.
				if text, _ := os.ReadFile(filepath.Join(data, "runs", id, logFile)); strings.Contains(string(text), `"begin"`) {
					break
				}
			}
			time.Sleep(time.Duration(rand.IntN(2000)) * time.Millisecond)
			if err := Cancel(t.Context(), data, runs, Request{By: ByCommand}); err != nil {
				t.Error(err)
			}
			if exists, err := apple.Exists(t.Context(), id); err != nil || exists {
				t.Errorf("the machine of %s is still there: %v", id, err)
			}
			result, err := Find(data, id)
			if err != nil || result.Status != Canceled {
				t.Errorf("%+v %v", result, err)
				return
			}
			fmt.Fprintf(t.Output(), "%s after %d ms with %d steps\n", id, result.Milliseconds, len(result.Steps))
		})
	}
	group.Wait()
	// A machine that was still being created would appear only after its removal.
	for began := time.Now(); time.Since(began) < 4*time.Second; time.Sleep(250 * time.Millisecond) {
		out, err := exec.Command("container", "list", "--all", "--format", "json").Output()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(out), filepath.Base(data)) {
			t.Fatalf("a machine appeared after the end of its run: %s", out)
		}
	}
	if out, _ := exec.Command("pgrep", "-fl", "label harbour.home="+data+" ").Output(); len(out) != 0 {
		t.Errorf("a process is left: %s", out)
	}
	if left, _ := filepath.Glob(filepath.Join(data, "*.sock")); len(left) != 0 {
		t.Errorf("channels were left behind: %v", left)
	}
}

// The images are small, and all of them have the same version of Debian.
func TestVMSeveralTools(t *testing.T) {
	t.Parallel()
	result, out := inVM(t, t.Context(), `
tools:
  python: ["3.12-slim", "3.13-slim"]
  node: ["22-slim", "24-slim"]
limits: {memory: 1GB}
env: {LANG: mine}
steps:
  - run: |
      echo "LANG is $LANG"
      python3 -c 'import ssl, sqlite3, ctypes, lzma; print("python works")'
      node -e 'require("crypto"); console.log("node works")'
      npm --version >/dev/null && pip --version >/dev/null
      echo "found $(python3 -c 'import sys; print("%d.%d" % sys.version_info[:2])') $(node -p 'process.versions.node.split(".")[0]')"
`, map[string]string{})
	want(t, result, out, Passed, "stdout|found 3.12 22", "stdout|found 3.12 24", "stdout|found 3.13 22", "stdout|found 3.13 24", "stdout|python works", "stdout|node works", "stdout|LANG is mine")
	if len(result.Versions) != 4 {
		t.Errorf("%d results", len(result.Versions))
	}
}

// The value contains commands for a shell, and an earlier step put a link where a
// later one writes its outputs.
func TestVMOutputs(t *testing.T) {
	t.Parallel()
	result, out := inVM(t, t.Context(), `
limits: {memory: 512MB}
parts: {read: part.yml}
steps:
  - {name: Read, use: read}
  - name: Trap
    run: ln -s /etc/passwd "$HOME/.harbour-output-3"
  - name: Admin
    root: true
    outputs: {WHO: {options: [root]}, SIZE: {type: number}}
    run: |
      echo "WHO=$(whoami)" >> "$HARBOUR_OUTPUT"
      echo "SIZE=12" >> "$HARBOUR_OUTPUT"
  - name: Show
    env:
      TITLE: {from: Read}
      WHO: {from: Admin}
    run: |
      echo "title: $TITLE"
      echo "who: $WHO, none: ${SIZE-none}"
      test ! -e /tmp/executed && grep -q root:x /etc/passwd && echo safe
`, map[string]string{
		"part.yml":  "version: 1\nsteps: [{name: Title, outputs: {TITLE: }, run: 'echo \"TITLE=$(cat title.txt)\" >> \"$HARBOUR_OUTPUT\"'}]\n",
		"title.txt": "$(touch /tmp/executed); `touch /tmp/executed` \"' && touch /tmp/executed\n",
	})
	want(t, result, out, Passed, "stdout|title: $(touch /tmp/executed); `touch /tmp/executed` \"' && touch /tmp/executed\n", "stdout|who: root, none: none", "stdout|safe")
	if got := result.Steps[2].Outputs; got["WHO"] != "root" || got["SIZE"] != "12" {
		t.Errorf("%v", got)
	}
}
