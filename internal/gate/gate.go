// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package gate is the only way out of a virtual machine. The machine has no
// network card. Its programs talk to a proxy whose decisions are made here, on
// the host. Everything that arrives is untrusted.
package gate

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mughr4m/harbour/internal/recipe"
)

const (
	keepIdle       = 8   // connections kept ready for the machine
	maxOpen        = 128 // connections at one time
	maxHeader      = 64 << 10
	maxBlocked     = 100 // different blocked sites that are remembered
	maxReached     = 100 // different reached sites that are counted by their own name
	dialPause      = 50 * time.Millisecond
	lostAfter      = 15 * time.Second // without any connection into the machine
	dialTimeout    = 15 * time.Second
	attemptDelay   = 250 * time.Millisecond
	maxAttempts    = 8 // addresses of one site
	headerTimeout  = 30 * time.Second
	idleTimeout    = 5 * time.Minute
	halfCloseDelay = 30 * time.Second
	startByte      = 'S'
)

// NotNamed is the reason for a site that the recipe does not name.
const NotNamed = "not named in the recipe"

// Offline is the reason for every site of a run without a connection.
const Offline = "this run is offline"

// Blocked is a site that a step tried to reach without being allowed to.
type Blocked struct {
	Site   string `json:"site"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// Traffic is what a step exchanged with one site.
type Traffic struct {
	Site        string `json:"site"`
	Connections int    `json:"connections"`
	Sent        int64  `json:"bytes_sent"`
	Received    int64  `json:"bytes_received"`
}

// Gate lets one step reach the sites that its recipe names.
type Gate struct {
	sites   []recipe.Site
	offline bool

	// Tests replace these two.
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	public func(netip.Addr) bool

	mu       sync.Mutex
	blocked  []Blocked
	reached  []*Traffic
	onBlock  func(Blocked)
	sent     int64
	received int64
	most     int64 // Bytes that may arrive. 0 for no limit.
}

// New makes a gate for one step. onBlock is called the first time that each
// site is blocked, and may be nil.
func New(sites []recipe.Site, onBlock func(Blocked)) *Gate {
	return &Gate{
		sites:   sites,
		onBlock: onBlock,
		public:  isPublic,
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
	}
}

// NewOffline makes a gate that lets nothing through.
func NewOffline(onBlock func(Blocked)) *Gate {
	g := New(nil, onBlock)
	g.offline = true
	return g
}

// Blocked lists the sites that were refused.
func (g *Gate) Blocked() []Blocked {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.blocked)
}

// Traffic returns the bytes that left and entered the machine.
func (g *Gate) Traffic() (sent, received int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sent, g.received
}

// Reached lists the sites that were reached, in the order of their first
// connection.
func (g *Gate) Reached() []Traffic {
	g.mu.Lock()
	defer g.mu.Unlock()
	var all []Traffic
	for _, traffic := range g.reached {
		all = append(all, *traffic)
	}
	return all
}

// reach counts a connection to a site. A name such as "*.example.org" allows any
// number of hosts. Those after the limit are counted together under that name.
func (g *Gate) reach(host string, port int, allowed recipe.Site) *Traffic {
	g.mu.Lock()
	defer g.mu.Unlock()
	find := func(site string) *Traffic {
		for _, traffic := range g.reached {
			if traffic.Site == site {
				return traffic
			}
		}
		return nil
	}
	name := siteName(host, port)
	traffic := find(name)
	if traffic == nil && len(g.reached) >= maxReached {
		name = allowed.String()
		traffic = find(name)
	}
	if traffic == nil {
		traffic = &Traffic{Site: name}
		g.reached = append(g.reached, traffic)
	}
	traffic.Connections++
	return traffic
}

// Listen offers the gate as a proxy to a program on this computer, until the
// context ends, and returns its address. Other programs could use it in that
// time, but it leads only to the named sites. After most bytes have arrived, all
// connections end.
func (g *Gate) Listen(ctx context.Context, most int64) (string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	g.most = most
	context.AfterFunc(ctx, func() { listener.Close() })
	open := make(chan struct{}, maxOpen)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			open <- struct{}{}
			go func() {
				defer func() { <-open }()
				defer conn.Close()
				stop := context.AfterFunc(ctx, func() { conn.Close() })
				defer stop()
				g.answer(ctx, conn)
			}()
		}
	}()
	return listener.Addr().String(), nil
}

// Serve opens connections into the machine and answers what its programs ask
// for, until the context ends. All open connections are closed before it
// returns. It returns an error if the machine cannot be reached any more.
func (g *Gate) Serve(ctx context.Context, dial func(context.Context) (net.Conn, error)) error {
	return g.serve(ctx, dial, lostAfter)
}

func (g *Gate) serve(ctx context.Context, dial func(context.Context) (net.Conn, error), patience time.Duration) error {
	ctx, cancel := context.WithCancel(ctx)
	var group sync.WaitGroup
	defer group.Wait()
	defer cancel()
	open := make(chan struct{}, maxOpen)
	idle := make(chan struct{}, keepIdle)
	var failing time.Time // Since when no connection was possible.
	for {
		select {
		case <-ctx.Done():
			return nil
		case idle <- struct{}{}:
		}
		select {
		case <-ctx.Done():
			return nil
		case open <- struct{}{}:
		}
		conn, err := dial(ctx)
		if err != nil {
			<-idle
			<-open
			if failing.IsZero() {
				failing = time.Now()
			} else if ctx.Err() == nil && time.Since(failing) >= patience {
				return fmt.Errorf("the virtual machine cannot be reached: %w", err)
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(dialPause):
			}
			continue
		}
		failing = time.Time{}
		group.Go(func() {
			defer func() { <-open }()
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			defer stop()
			defer conn.Close()
			start := make([]byte, 1)
			_, err := io.ReadFull(conn, start)
			if err != nil { // The relay is gone. Do not dial again at once.
				select {
				case <-ctx.Done():
				case <-time.After(dialPause):
				}
			}
			<-idle
			if err == nil && start[0] == startByte {
				g.answer(ctx, conn)
			}
		})
	}
}

// answer handles one request. A machine that needs more opens more connections.
func (g *Gate) answer(ctx context.Context, conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(headerTimeout))
	limited := &io.LimitedReader{R: conn, N: maxHeader}
	reader := bufio.NewReader(limited)
	request, err := http.ReadRequest(reader)
	if err != nil {
		reply(conn, http.StatusBadRequest, "Harbour could not read this request.")
		return
	}
	limited.N = 1 << 62
	_ = conn.SetReadDeadline(time.Time{})

	host, port, err := target(request)
	if err != nil {
		reply(conn, http.StatusBadRequest, "Harbour allows only web addresses here.")
		return
	}
	site := net.JoinHostPort(host, strconv.Itoa(port))
	allowed := slices.IndexFunc(g.sites, func(s recipe.Site) bool { return s.Allows(host, port) })
	if allowed < 0 {
		reason := NotNamed
		if g.offline {
			reason = Offline
		}
		g.block(host, port, reason)
		explain := "The recipe does not name it for this step."
		if g.offline {
			explain = "This run is offline."
		}
		reply(conn, http.StatusForbidden, fmt.Sprintf("Harbour blocked %s. %s", site, explain))
		return
	}
	upstream, err := g.connect(ctx, host, port)
	if errors.Is(err, errPrivate) {
		g.block(host, port, "the name leads to a private address")
		reply(conn, http.StatusForbidden, fmt.Sprintf("Harbour blocked %s, because it leads to a private address.", site))
		return
	}
	if err != nil {
		reply(conn, http.StatusBadGateway, fmt.Sprintf("Harbour could not reach %s.", site))
		return
	}
	defer upstream.Close()
	upstream = &counted{Conn: upstream, gate: g, traffic: g.reach(host, port, g.sites[allowed])}
	stop := context.AfterFunc(ctx, func() { upstream.Close() })
	defer stop()

	if request.Method == http.MethodConnect {
		if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err == nil {
			g.join(conn, reader, upstream)
		}
		return
	}
	g.forward(conn, request, upstream)
}

// target reads the host and port from a proxy request.
func target(request *http.Request) (string, int, error) {
	address, port := request.URL.Host, 80
	if request.Method == http.MethodConnect {
		address, port = request.Host, 443
	} else if request.URL.Scheme != "http" {
		return "", 0, errors.New("not a proxy request")
	}
	host := address
	if name, text, err := net.SplitHostPort(address); err == nil {
		number, err := strconv.ParseUint(text, 10, 16)
		if err != nil || number == 0 {
			return "", 0, errors.New("wrong port")
		}
		host, port = name, int(number)
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" || len(host) > 253 || strings.ContainsFunc(host, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && !strings.ContainsRune(".-_:", r)
	}) {
		return "", 0, errors.New("wrong host")
	}
	return host, port, nil
}

var (
	errPrivate = errors.New("private address")
	errTooMuch = errors.New("too much data")
)

// connect looks the name up itself and connects to exactly the address that it
// checked, so a name cannot change between the check and the connection.
func (g *Gate) connect(ctx context.Context, host string, port int) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	addresses, err := g.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	var allowed []netip.AddrPort
	for _, address := range addresses {
		if g.public(address) {
			allowed = append(allowed, netip.AddrPortFrom(address.Unmap(), uint16(port)))
		}
	}
	if len(allowed) == 0 {
		if len(addresses) > 0 {
			return nil, errPrivate
		}
		return nil, errors.New("the name has no address")
	}
	return race(ctx, alternate(allowed))
}

// alternate mixes the two address families, so that one that does not work here
// cannot delay a connection for long.
func alternate(addresses []netip.AddrPort) []netip.AddrPort {
	var same, other []netip.AddrPort
	for _, address := range addresses {
		if address.Addr().Is4() == addresses[0].Addr().Is4() {
			same = append(same, address)
		} else {
			other = append(other, address)
		}
	}
	mixed := make([]netip.AddrPort, 0, len(addresses))
	for i := range max(len(same), len(other)) {
		if i < len(same) {
			mixed = append(mixed, same[i])
		}
		if i < len(other) {
			mixed = append(mixed, other[i])
		}
	}
	return mixed[:min(len(mixed), maxAttempts)]
}

// race tries the next address when one has not answered after a short time, as
// RFC 8305 recommends. The first connection wins. Without this, one lost packet
// delays a connection by seconds.
func race(ctx context.Context, addresses []netip.AddrPort) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type attempt struct {
		conn net.Conn
		err  error
	}
	results := make(chan attempt, len(addresses))
	started, ended := 0, 0
	start := func() {
		address := addresses[started].String()
		started++
		go func() {
			var dialer net.Dialer
			conn, err := dialer.DialContext(ctx, "tcp", address)
			results <- attempt{conn, err}
		}()
	}
	start()
	next := time.NewTicker(attemptDelay)
	defer next.Stop()
	for {
		select {
		case <-next.C:
			if started < len(addresses) {
				start()
			}
		case result := <-results:
			ended++
			if result.err == nil {
				go func(waiting int) {
					for range waiting {
						if late := <-results; late.conn != nil {
							late.conn.Close()
						}
					}
				}(started - ended)
				return result.conn, nil
			}
			if started < len(addresses) {
				start()
			} else if ended == started {
				return nil, result.err
			}
		}
	}
}

// forward sends one plain web request. It builds the request again, so nothing
// that the machine hid behind the first one can reach the site.
func (g *Gate) forward(conn net.Conn, request *http.Request, upstream net.Conn) {
	used := false
	transport := &http.Transport{
		DisableKeepAlives:     true,
		DisableCompression:    true,
		ResponseHeaderTimeout: idleTimeout,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			if used {
				return nil, errors.New("only one connection is allowed")
			}
			used = true
			return upstream, nil
		},
	}
	request.RequestURI = ""
	request.Host = request.URL.Host
	for _, name := range []string{"Proxy-Connection", "Proxy-Authorization", "Connection", "Upgrade", "Te", "Trailer"} {
		request.Header.Del(name)
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		reply(conn, http.StatusBadGateway, "Harbour could not reach the site.")
		return
	}
	defer response.Body.Close()
	response.Close = true
	_ = response.Write(conn)
}

// join copies an encrypted connection in both directions.
func (g *Gate) join(conn net.Conn, buffered io.Reader, upstream net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, buffered)
		closeWrite(upstream)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, upstream)
		closeWrite(conn)
		done <- struct{}{}
	}()
	<-done
	select {
	case <-done:
	case <-time.After(halfCloseDelay):
		conn.Close()
		upstream.Close()
		<-done
	}
}

func closeWrite(conn net.Conn) {
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
}

// counted counts the bytes of a connection to a site and ends it when nothing
// moves for a long time.
type counted struct {
	net.Conn
	gate    *Gate
	traffic *Traffic // Of its site.
}

// CloseWrite passes on that one side has ended.
func (c *counted) CloseWrite() error {
	closeWrite(c.Conn)
	return nil
}

func (c *counted) Read(data []byte) (int, error) {
	_ = c.Conn.SetReadDeadline(time.Now().Add(idleTimeout))
	n, err := c.Conn.Read(data)
	c.gate.mu.Lock()
	c.gate.received += int64(n)
	c.traffic.Received += int64(n)
	if c.gate.most > 0 && c.gate.received > c.gate.most {
		n, err = 0, errTooMuch
	}
	c.gate.mu.Unlock()
	return n, err
}

func (c *counted) Write(data []byte) (int, error) {
	_ = c.Conn.SetDeadline(time.Now().Add(idleTimeout))
	n, err := c.Conn.Write(data)
	c.gate.mu.Lock()
	c.gate.sent += int64(n)
	c.traffic.Sent += int64(n)
	c.gate.mu.Unlock()
	return n, err
}

// siteName is a site as a recipe would name it.
func siteName(host string, port int) string {
	if port == 80 || port == 443 {
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func (g *Gate) block(host string, port int, reason string) {
	site := siteName(host, port)
	g.mu.Lock()
	for i := range g.blocked {
		if g.blocked[i].Site == site && g.blocked[i].Reason == reason {
			g.blocked[i].Count++
			g.mu.Unlock()
			return
		}
	}
	entry := Blocked{Site: site, Reason: reason, Count: 1}
	if len(g.blocked) >= maxBlocked {
		g.mu.Unlock()
		return
	}
	g.blocked = append(g.blocked, entry)
	g.mu.Unlock()
	if g.onBlock != nil {
		g.onBlock(entry)
	}
}

func reply(conn net.Conn, status int, message string) {
	_ = conn.SetWriteDeadline(time.Now().Add(headerTimeout))
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s\n",
		status, http.StatusText(status), len(message)+1, message)
}
