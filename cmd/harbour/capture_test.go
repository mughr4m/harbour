// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

//go:build darwin

package main

import (
	"crypto/tls"
	"encoding/json"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/run"
)

// A small image that nothing else here uses, so the run has to download it.
const captureImage = "docker.io/library/alpine:3.19"

// TestSystemContactsOnlyListedSites records the connections of the service, its
// runs, Git and Apple's container program while a trigger starts a run that
// downloads an image and a part and reaches a site. Each address must belong to a
// site that harbour connections lists.
func TestSystemContactsOnlyListedSites(t *testing.T) {
	i := install(t)
	const engine = "/opt/homebrew/opt/container/bin/container"
	if exec.Command(engine, "image", "inspect", captureImage).Run() == nil {
		t.Fatalf("%s is already on this computer, so its download cannot be seen", captureImage)
	}
	t.Cleanup(func() { _ = exec.Command(engine, "image", "delete", captureImage).Run() })
	const recipe = "version: 1\nimage: " + captureImage + `
limits: {memory: 512MB}
steps:
  - {name: Reach, run: wget -q -O /dev/null http://example.org, network: [example.org]}
`
	project := write(t, recipe)

	stop := record(t)
	i.must("start")
	i.must("trigger", "add", "--schedule", "* * * * *", project)
	// A trigger accepts only parts that are on this computer. This one comes later,
	// so the service has to download it. Its steps fail here, because the image has no Go.
	const part = `  - {use: go, network: [proxy.golang.org, sum.golang.org]}
parts:
  go: {git: https://github.com/mughr4m/harbour, commit: c18f2a86bb99aa4d8e3c1a581190e8321e1298f1, file: parts/go.yml}
`
	if err := os.WriteFile(filepath.Join(project, "harbour.yml"), []byte(recipe+part), 0o644); err != nil {
		t.Fatal(err)
	}
	var log string
	i.until("the run of the trigger ends", 2*time.Minute, func() bool {
		log = i.must("trigger", "log", "--json")
		return strings.Contains(log, `"event":"ended"`)
	})
	i.must("trigger", "pause")
	result, err := run.Find(i.data, "")
	if err != nil || len(result.Steps) < 2 {
		t.Fatalf("the run ended too early: %v %+v\n%s", err, result, log)
	}
	contacted := stop()
	if result.Steps[0].Status != run.Passed {
		t.Errorf("%+v", result)
	}

	var list struct {
		Engine   run.Connection
		Projects []projectSites
	}
	if err := json.Unmarshal([]byte(i.must("connections", "--json", project)), &list); err != nil || len(list.Projects) != 1 || !list.Projects[0].Complete {
		t.Fatalf("%v %+v", err, list)
	}
	seen := map[string]bool{}
	for address, programs := range contacted {
		purpose, site := belongs(t, address, append(list.Projects[0].Connections, list.Engine))
		if site == "" {
			t.Errorf("%v contacted %s, which belongs to no listed site", programs, address)
			continue
		}
		seen[purpose] = true
		t.Logf("%v contacted %s at %s", programs, site, address)
	}
	// Otherwise a record of nothing would look like a pass.
	for _, purpose := range []string{run.ForImage, run.ForPart, run.ForStep} {
		if !seen[purpose] {
			t.Errorf("no connection for the %s was recorded, so this shows nothing: %v", purpose, contacted)
		}
	}
}

// record lists the connections of Harbour's programs again and again, because a
// capture of packets needs the rights of an administrator. One look takes much
// less time than a request to a site.
func record(t *testing.T) (stop func() map[netip.AddrPort][]string) {
	t.Helper()
	found := map[netip.AddrPort][]string{}
	end, ended := make(chan struct{}), make(chan struct{})
	looks, longest := 0, time.Duration(0)
	go func() {
		defer close(ended)
		for {
			select {
			case <-end:
				return
			default:
			}
			began := time.Now()
			// It ends with an error if there is no connection at all.
			out, _ := exec.Command("/usr/sbin/lsof", "-nP", "-i", "-a", "-c", "harbour", "-c", "git", "-c", "container", "-F", "cn").Output()
			remotes(string(out), found)
			looks, longest = looks+1, max(longest, time.Since(began))
		}
	}()
	var once sync.Once
	stop = func() map[netip.AddrPort][]string {
		once.Do(func() { close(end) })
		<-ended
		return found
	}
	t.Cleanup(func() {
		stop()
		t.Logf("looked %d times, and the longest look took %v", looks, longest)
		if looks == 0 || longest > time.Second {
			t.Error("the looks were too slow to see every connection")
		}
	})
	return stop
}

// remotes adds the public addresses in one list, with the programs that contacted
// them.
func remotes(list string, found map[netip.AddrPort][]string) {
	program := ""
	for line := range strings.Lines(list) {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "c"); ok {
			program = name
		}
		_, far, ok := strings.Cut(line, "->")
		if !ok || line[0] != 'n' {
			continue
		}
		address, err := netip.ParseAddrPort(far)
		if err != nil || !address.Addr().IsGlobalUnicast() || address.Addr().IsPrivate() || slices.Contains(found[address], program) {
			continue
		}
		found[address] = append(found[address], program)
	}
}

// belongs finds the listed site behind an address. Large sites have more
// addresses than one answer of the DNS holds. Then the address must be in the same
// network as one from the DNS, and must have the certificate of the site. This can
// confuse two sites of one owner, such as those of Docker, but not two owners.
func belongs(t *testing.T, address netip.AddrPort, list []run.Connection) (purpose, site string) {
	t.Helper()
	network := func(address netip.Addr) netip.Prefix {
		bits := 32
		if address.Is4() {
			bits = 16
		}
		found, _ := address.Prefix(bits)
		return found
	}
	for _, one := range list {
		for _, site := range one.Sites {
			found, _ := net.DefaultResolver.LookupNetIP(t.Context(), "ip", site)
			near := false
			for _, other := range found {
				if other.Unmap() == address.Addr() {
					return one.Purpose, site
				}
				near = near || network(other.Unmap()) == network(address.Addr())
			}
			if !near || address.Port() != 443 {
				continue
			}
			connection, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", address.String(), &tls.Config{ServerName: site})
			if err == nil {
				connection.Close()
				return one.Purpose, site
			}
		}
	}
	return "", ""
}

func TestRemotes(t *testing.T) {
	found := map[netip.AddrPort][]string{}
	for range 2 {
		remotes(`p12
charbour
f5
n127.0.0.1:8021
n192.168.1.5:50000->20.233.83.145:443
n[fe80::1]:50001->[fe80::2]:443
n127.0.0.1:50005->127.0.0.1:50006
p13
ccontainer-core-images
f6
n192.168.1.5:50002->20.233.83.145:443
n[2001:db8::5]:50003->[2606:4700:10::6814:179a]:443
n192.168.64.1:5353->192.168.64.2:53
`, found)
	}
	want := map[netip.AddrPort][]string{
		netip.MustParseAddrPort("20.233.83.145:443"):             {"harbour", "container-core-images"},
		netip.MustParseAddrPort("[2606:4700:10::6814:179a]:443"): {"container-core-images"},
	}
	if !maps.EqualFunc(found, want, slices.Equal) {
		t.Errorf("%v", found)
	}
}
