package controller

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// ProxyForwarder listens on localhost and forwards all traffic to an upstream
// authenticated proxy. It handles CONNECT tunnels (HTTPS) and plain HTTP
// requests, adding Proxy-Authorization headers for the upstream proxy.
// Chrome uses this as a no-auth proxy via --proxy-server, so DNS, TLS,
// and WebSocket all route through the upstream proxy at the socket level.
type ProxyForwarder struct {
	listener     net.Listener
	upstreamAddr string // host:port of the authenticated proxy
	proxyAuth    string // base64(user:pass) for Proxy-Authorization
	done         chan struct{}
	wg           sync.WaitGroup
	closeOnce    sync.Once

	connMu      sync.Mutex
	activeConns map[net.Conn]struct{} // tracked connections for force-close on shutdown
}

// NewProxyForwarder starts a local TCP proxy on a random port that forwards
// to the given upstream proxy with authentication.
func NewProxyForwarder(upstreamHost, upstreamPort, user, pass string) (*ProxyForwarder, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("failed to listen: %w", err)
	}

	pf := &ProxyForwarder{
		listener:     listener,
		upstreamAddr: net.JoinHostPort(upstreamHost, upstreamPort),
		proxyAuth:    base64.StdEncoding.EncodeToString([]byte(user + ":" + pass)),
		done:         make(chan struct{}),
		activeConns:  make(map[net.Conn]struct{}),
	}

	pf.wg.Add(1)
	go pf.acceptLoop()

	return pf, nil
}

// Addr returns the local address (127.0.0.1:<port>) for Chrome's --proxy-server flag.
func (pf *ProxyForwarder) Addr() string {
	return pf.listener.Addr().String()
}

// Close stops accepting new connections, force-closes all active tunnels,
// and waits briefly for goroutines to exit. Safe to call multiple times.
func (pf *ProxyForwarder) Close() error {
	var err error
	pf.closeOnce.Do(func() {
		close(pf.done)
		err = pf.listener.Close()

		// Force-break all blocked reads by setting an immediate deadline,
		// then close the connections. On Windows, Close() alone doesn't
		// always wake blocked Read/Write syscalls.
		pf.connMu.Lock()
		for conn := range pf.activeConns {
			conn.SetDeadline(time.Now())
			conn.Close()
		}
		pf.connMu.Unlock()

		// Wait briefly for goroutines to exit — don't block forever
		// if Windows IO doesn't release promptly
		done := make(chan struct{})
		go func() { pf.wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	})
	return err
}

func (pf *ProxyForwarder) trackConn(conn net.Conn) {
	pf.connMu.Lock()
	pf.activeConns[conn] = struct{}{}
	pf.connMu.Unlock()
}

func (pf *ProxyForwarder) untrackConn(conn net.Conn) {
	pf.connMu.Lock()
	delete(pf.activeConns, conn)
	pf.connMu.Unlock()
}

func (pf *ProxyForwarder) acceptLoop() {
	defer pf.wg.Done()
	for {
		conn, err := pf.listener.Accept()
		if err != nil {
			select {
			case <-pf.done:
				return
			default:
				continue
			}
		}
		pf.wg.Add(1)
		go func() {
			defer pf.wg.Done()
			pf.handleConn(conn)
		}()
	}
}

func (pf *ProxyForwarder) handleConn(clientConn net.Conn) {
	pf.trackConn(clientConn)
	defer pf.untrackConn(clientConn)
	defer clientConn.Close()

	br := bufio.NewReader(clientConn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}

	if req.Method == "CONNECT" {
		pf.handleConnect(clientConn, br, req)
	} else {
		pf.handleHTTP(clientConn, req)
	}
}

// handleConnect tunnels HTTPS traffic: dial upstream, send CONNECT with auth,
// then bidirectionally copy bytes between Chrome and the upstream proxy.
func (pf *ProxyForwarder) handleConnect(clientConn net.Conn, br *bufio.Reader, req *http.Request) {
	upstream, err := net.Dial("tcp", pf.upstreamAddr)
	if err != nil {
		clientConn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}
	pf.trackConn(upstream)
	defer pf.untrackConn(upstream)
	defer upstream.Close()

	// Send CONNECT to upstream with Proxy-Authorization
	connectReq := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: Basic %s\r\n\r\n",
		req.Host, req.Host, pf.proxyAuth)
	if _, err := upstream.Write([]byte(connectReq)); err != nil {
		clientConn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}

	// Read upstream's response to CONNECT
	upstreamBr := bufio.NewReader(upstream)
	resp, err := http.ReadResponse(upstreamBr, req)
	if err != nil {
		clientConn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}
	resp.Body.Close()

	if resp.StatusCode != 200 {
		if resp.StatusCode == 407 {
			authHeader := resp.Header.Get("Proxy-Authenticate")
			fmt.Printf("[ProxyForwarder] Upstream returned 407 (Proxy-Authenticate: %s) for CONNECT %s\n",
				authHeader, req.Host)
		}
		// Always return 502 — never forward proxy auth challenges to Chrome
		clientConn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}

	// Tell Chrome the tunnel is established
	clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))

	// Bidirectional tunnel — when one direction closes, shut down both sides
	// so neither io.Copy goroutine hangs on a half-open connection.
	var copyWg sync.WaitGroup
	copyWg.Add(2)
	go func() {
		defer copyWg.Done()
		io.Copy(upstream, br)
		upstream.Close() // half-close: signals the other direction to finish
	}()
	go func() {
		defer copyWg.Done()
		io.Copy(clientConn, upstreamBr)
		clientConn.Close() // half-close: signals the other direction to finish
	}()
	copyWg.Wait()
}

// handleHTTP forwards plain HTTP requests to the upstream proxy with auth.
func (pf *ProxyForwarder) handleHTTP(clientConn net.Conn, req *http.Request) {
	upstream, err := net.Dial("tcp", pf.upstreamAddr)
	if err != nil {
		clientConn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}
	pf.trackConn(upstream)
	defer pf.untrackConn(upstream)
	defer upstream.Close()

	// Add auth and forward in proxy form (absolute URI)
	req.Header.Set("Proxy-Authorization", "Basic "+pf.proxyAuth)
	if err := req.WriteProxy(upstream); err != nil {
		clientConn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}

	// Read and inspect upstream response before relaying
	upstreamBr := bufio.NewReader(upstream)
	resp, respErr := http.ReadResponse(upstreamBr, req)
	if respErr != nil {
		clientConn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == 407 {
		authHeader := resp.Header.Get("Proxy-Authenticate")
		fmt.Printf("[ProxyForwarder] Upstream returned 407 (Proxy-Authenticate: %s) for %s %s\n",
			authHeader, req.Method, req.URL)
		clientConn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}
	resp.Write(clientConn)
}
