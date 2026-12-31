// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package gate

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/recipe"
)

// machine stands in for the relay inside a virtual machine: it pairs each
// program with a connection that the gate opened.
func machine(t *testing.T, g *Gate) (proxy string) {
	t.Helper()
	idle := make(chan net.Conn, 256)
	ctx, cancel := context.WithCancel(t.Context())
	var group sync.WaitGroup
	group.Go(func() {
		_ = g.Serve(ctx, func(context.Context) (net.Conn, error) {
			host, guest := tcpPair(t)
			idle <- guest
			return host, nil
		})
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			program, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				host := <-idle
				_, _ = host.Write([]byte{startByte})
				go func() { _, _ = io.Copy(host, program); closeWrite(host) }()
				_, _ = io.Copy(program, host)
				program.Close()
				host.Close()
			}()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		cancel()
		stopped := make(chan struct{})
		go func() { group.Wait(); close(stopped) }()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("the gate did not stop")
		}
	})
	return listener.Addr().String()
}

func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Error(err)
	}
	defer listener.Close()
	a, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Error(err)
	}
	b, err := listener.Accept()
	if err != nil {
		t.Error(err)
	}
	return a, b
}

func open(g *Gate) *Gate {
	g.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	g.public = func(netip.Addr) bool { return true }
	return g
}

func client(proxy string) *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		Proxy:           http.ProxyURL(&url.URL{Scheme: "http", Host: proxy}),
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // The test server signs its own certificate.
	}}
}

// settled returns the traffic once the sites add up to the total. The last bytes
// of a connection can arrive after its answer.
func settled(t *testing.T, g *Gate) (sent, received int64, reached []Traffic) {
	t.Helper()
	var missingSent, missingReceived int64
	for range 500 {
		sent, received = g.Traffic()
		reached = g.Reached()
		missingSent, missingReceived = sent, received
		for _, traffic := range reached {
			missingSent, missingReceived = missingSent-traffic.Sent, missingReceived-traffic.Received
		}
		if missingSent == 0 && missingReceived == 0 {
			return sent, received, reached
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("the sites miss %d sent and %d received bytes", missingSent, missingReceived)
	return sent, received, reached
}

func port(server *httptest.Server) int { return server.Listener.Addr().(*net.TCPAddr).Port }

func TestAllowedSite(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s %d %q", r.Host, r.URL.Path, len(body), r.Header.Get("Proxy-Authorization"))
	})
	for name, server := range map[string]*httptest.Server{"http": httptest.NewServer(handler), "https": httptest.NewTLSServer(handler)} {
		t.Run(name, func(t *testing.T) {
			defer server.Close()
			g := open(New([]recipe.Site{{Host: "site.test", Port: port(server)}}, nil))
			c := client(machine(t, g))
			c.Transport.(*http.Transport).DisableKeepAlives = true // Each request has its own connection.
			var group sync.WaitGroup
			for range 40 { // More than the gate keeps ready.
				group.Go(func() {
					address := fmt.Sprintf("%s://site.test:%d/a", name, port(server))
					response, err := c.Post(address, "text/plain", strings.NewReader(strings.Repeat("x", 100_000)))
					if err != nil {
						t.Error(err)
						return
					}
					defer response.Body.Close()
					body, _ := io.ReadAll(response.Body)
					if want := fmt.Sprintf("site.test:%d /a 100000 \"\"", port(server)); string(body) != want {
						t.Errorf("got %q, want %q", body, want)
					}
				})
			}
			group.Wait()
			sent, received, reached := settled(t, g)
			if want := (Traffic{fmt.Sprintf("site.test:%d", port(server)), 40, sent, received}); !slices.Equal(reached, []Traffic{want}) {
				t.Errorf("reached %+v, want %+v", reached, want)
			}
			if sent < 4_000_000 || received == 0 {
				t.Errorf("counted %d and %d bytes", sent, received)
			}
			if len(g.Blocked()) != 0 {
				t.Errorf("blocked %v", g.Blocked())
			}
		})
	}
}

func TestOtherSitesAreBlocked(t *testing.T) {
	reached := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer server.Close()
	var seen []Blocked
	g := open(New([]recipe.Site{{Host: "good.test"}}, func(b Blocked) { seen = append(seen, b) }))
	c := client(machine(t, g))
	for range 2 {
		response, err := c.Get(fmt.Sprintf("http://bad.test:%d/", port(server)))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "bad.test") {
			t.Errorf("%d %q", response.StatusCode, body)
		}
	}
	if _, err := c.Get("https://good.test.bad.test/"); err == nil {
		t.Error("a longer name was allowed")
	}
	if reached || len(seen) != 2 || g.Blocked()[0].Count != 2 {
		t.Errorf("reached %v, reported %v, blocked %v", reached, seen, g.Blocked())
	}
}

// A site that is allowed must not lead to this computer or its network.
func TestNamesThatLeadHome(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "192.168.1.1", "::1", "::ffff:10.0.0.1", "64:ff9b::a00:1", "169.254.169.254"} {
		g := New([]recipe.Site{{Host: "good.test"}}, nil)
		g.lookup = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(address)}, nil
		}
		response, err := client(machine(t, g)).Get("http://good.test/")
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden || len(g.Blocked()) != 1 {
			t.Errorf("%s: %d %v", address, response.StatusCode, g.Blocked())
		}
	}
}

func TestIsPublic(t *testing.T) {
	for _, address := range []string{"1.1.1.1", "151.101.0.223", "2606:4700:4700::1111", "::ffff:1.1.1.1"} {
		if !isPublic(netip.MustParseAddr(address)) {
			t.Errorf("%s was refused", address)
		}
	}
	for _, address := range []string{
		"0.0.0.0", "0.1.2.3", "10.1.2.3", "100.64.0.1", "127.0.0.1", "127.9.9.9", "169.254.1.1", "172.16.0.1", "172.31.255.255",
		"192.168.64.1", "192.0.0.8", "198.18.0.1", "224.0.0.1", "239.1.1.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::7f00:1", "::ffff:127.0.0.1", "::ffff:192.168.0.1", "64:ff9b::7f00:1", "2002:7f00:1::", "fc00::1", "fd12::1",
		"fe80::1", "fe80::1%en0", "ff02::1", "2001:db8::1",
	} {
		if isPublic(netip.MustParseAddr(address)) {
			t.Errorf("%s was allowed", address)
		}
	}
	own, _ := net.InterfaceAddrs()
	for _, item := range own {
		if network, ok := item.(*net.IPNet); ok {
			address, _ := netip.AddrFromSlice(network.IP)
			if isPublic(address) {
				t.Errorf("this computer's address %s was allowed", address)
			}
		}
	}
}

func TestStrangeRequests(t *testing.T) {
	g := open(New([]recipe.Site{{Host: "good.test"}}, nil))
	proxy := machine(t, g)
	for name, text := range map[string]string{
		"not http":         "\x16\x03\x01hello\r\n\r\n",
		"own page":         "GET / HTTP/1.1\r\nHost: good.test\r\n\r\n",
		"file address":     "GET file:///etc/passwd HTTP/1.1\r\nHost: good.test\r\n\r\n",
		"no host":          "CONNECT :443 HTTP/1.1\r\nHost: good.test\r\n\r\n",
		"wrong port":       "CONNECT good.test:0 HTTP/1.1\r\nHost: good.test\r\n\r\n",
		"control letters":  "CONNECT good.test%00.bad:443 HTTP/1.1\r\nHost: good.test\r\n\r\n",
		"very long header": "GET http://good.test/ HTTP/1.1\r\nA: " + strings.Repeat("a", maxHeader) + "\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := net.Dial("tcp", proxy)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			go func() { _, _ = io.WriteString(conn, text) }()
			response, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				var timeout net.Error
				if errors.As(err, &timeout) && timeout.Timeout() {
					t.Fatal("no answer")
				}
				return // The connection was closed, which is a refusal too.
			}
			response.Body.Close()
			if response.StatusCode != http.StatusBadRequest {
				t.Errorf("status %d", response.StatusCode)
			}
		})
	}
}

// Host names a different site than the address does. Only the address counts.
func TestHostHeaderCannotDiffer(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Host }))
	defer server.Close()
	g := open(New([]recipe.Site{{Host: "good.test", Port: port(server)}}, nil))
	conn, err := net.Dial("tcp", machine(t, g))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET http://good.test:%d/ HTTP/1.1\r\nHost: bad.test\r\n\r\n", port(server))
	if _, err := io.ReadAll(conn); err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("good.test:%d", port(server)); got != want {
		t.Errorf("the site saw %q, want %q", got, want)
	}
}

func TestRace(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	good := listener.Addr().(*net.TCPAddr).AddrPort()
	silent := netip.MustParseAddrPort("192.0.2.1:9") // Reserved for documentation, so it never answers.
	closed := netip.MustParseAddrPort("127.0.0.1:1")

	started := time.Now()
	conn, err := race(t.Context(), []netip.AddrPort{silent, closed, good})
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if took := time.Since(started); took > 2*time.Second {
		t.Errorf("an address that does not answer delayed the connection by %s", took)
	}
	if _, err := race(t.Context(), []netip.AddrPort{closed, closed}); err == nil {
		t.Error("a connection to a closed port worked")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := race(ctx, []netip.AddrPort{silent}); err == nil {
		t.Error("a silent address answered")
	}
}

func TestAlternate(t *testing.T) {
	var in []netip.AddrPort
	for _, text := range []string{"[2606:4700::1]:1", "[2606:4700::2]:1", "[2606:4700::3]:1", "1.1.1.1:1", "1.1.1.2:1"} {
		in = append(in, netip.MustParseAddrPort(text))
	}
	got := fmt.Sprint(alternate(in))
	if want := "[[2606:4700::1]:1 1.1.1.1:1 [2606:4700::2]:1 1.1.1.2:1 [2606:4700::3]:1]"; got != want {
		t.Errorf("got %s", got)
	}
}

// Programs on this computer, such as Git, can use the gate for a short time.
func TestListen(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", 100_000))
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	get := func(ctx context.Context, public bool, most int64, host string) (int, *Gate, error) {
		g := New([]recipe.Site{{Host: "example.com", Port: port}}, nil)
		g.lookup = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		if public {
			g.public = func(netip.Addr) bool { return true }
		}
		address, err := g.Listen(ctx, most)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(address, "127.0.0.1:") {
			t.Errorf("the gate listens at %s, where others can reach it", address)
		}
		if ctx.Err() != nil {
			time.Sleep(50 * time.Millisecond)
		}
		transport := server.Client().Transport.(*http.Transport).Clone()
		transport.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: address})
		defer transport.CloseIdleConnections()
		response, err := (&http.Client{Transport: transport}).Get(fmt.Sprintf("https://%s:%d/", host, port))
		if err != nil {
			return 0, g, err
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		return len(body), g, err
	}
	if n, _, err := get(t.Context(), true, 1<<20, "example.com"); n != 100_000 || err != nil {
		t.Errorf("%d bytes, %v", n, err)
	}
	if n, g, err := get(t.Context(), true, 50_000, "example.com"); err == nil || n > 50_000 {
		t.Errorf("over the limit: %d bytes, %v", n, err)
	} else if _, received := g.Traffic(); received <= 50_000 {
		t.Errorf("only %d bytes were counted", received)
	}
	if _, g, err := get(t.Context(), false, 1<<20, "example.com"); err == nil || len(g.Blocked()) != 1 || !strings.Contains(g.Blocked()[0].Reason, "private") {
		t.Errorf("a private address: %v, %v", err, g.Blocked())
	}
	if _, g, err := get(t.Context(), true, 1<<20, "www.example.com"); err == nil || len(g.Blocked()) != 1 || g.Blocked()[0].Reason != NotNamed {
		t.Errorf("another site: %v, %v", err, g.Blocked())
	}
	offline := NewOffline(nil)
	offline.lookup = func(context.Context, string) ([]netip.Addr, error) {
		t.Error("an offline gate asked for an address")
		return nil, errors.New("no")
	}
	mine, theirs := net.Pipe()
	go offline.answer(t.Context(), theirs)
	if _, err := io.WriteString(mine, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(mine), nil)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusForbidden || !strings.Contains(string(text), "offline") || len(offline.Blocked()) != 1 || offline.Blocked()[0].Reason != Offline {
		t.Errorf("offline: %d %s %v", response.StatusCode, text, offline.Blocked())
	}
	ended, end := context.WithCancel(t.Context())
	end()
	if _, _, err := get(ended, true, 1<<20, "example.com"); err == nil {
		t.Error("the gate stayed open after its end")
	}
}

func TestCountsBySite(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", len(r.URL.Path)))
	}))
	defer server.Close()
	g := open(New([]recipe.Site{{Host: "one.test", Port: port(server)}, {Host: "*.many.test", Port: port(server)}}, nil))
	c := client(machine(t, g))
	get := func(host string, length int) {
		response, err := c.Get(fmt.Sprintf("http://%s:%d/%s", host, port(server), strings.Repeat("a", length)))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
	}
	get("one.test", 1)
	get("blocked.test", 1)
	for i := range maxReached + 20 {
		get(fmt.Sprintf("h%d.many.test", i), 10)
	}
	get("one.test", 5000)

	_, _, reached := settled(t, g)
	if len(reached) != maxReached+1 {
		t.Fatalf("%d sites", len(reached))
	}
	if first := reached[0]; first.Site != fmt.Sprintf("one.test:%d", port(server)) || first.Connections != 2 || first.Sent < 5000 || first.Received < 5000 {
		t.Errorf("first site: %+v", first)
	}
	if last := reached[maxReached]; last.Site != fmt.Sprintf("*.many.test:%d", port(server)) || last.Connections != 21 {
		t.Errorf("the other sites: %+v", last)
	}
}

// A machine that cannot be reached any more is a problem, and a short gap is not.
func TestLostMachine(t *testing.T) {
	broken := errors.New("no such socket")
	began := time.Now()
	err := New(nil, nil).serve(t.Context(), func(context.Context) (net.Conn, error) { return nil, broken }, 200*time.Millisecond)
	if !errors.Is(err, broken) || time.Since(began) < 200*time.Millisecond {
		t.Errorf("%v after %s", err, time.Since(began))
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	tries := 0
	err = New(nil, nil).serve(ctx, func(context.Context) (net.Conn, error) {
		if tries++; tries%3 != 0 {
			return nil, broken
		}
		host, guest := net.Pipe()
		guest.Close()
		return host, nil
	}, 200*time.Millisecond)
	if err != nil {
		t.Errorf("short gaps: %v", err)
	}
}
