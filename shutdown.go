package main

import (
	"net"
	"net/http"
	"sync"
)

// WebView2 may open speculative TCP connections before sending an HTTP
// request. On window close, dispose only unused connections immediately;
// in-flight HTTP/tool handlers keep the normal graceful shutdown boundary.
type localConnections struct {
	mu      sync.Mutex
	unused  map[net.Conn]struct{}
	closing bool
}

func (c *localConnections) track(conn net.Conn, state http.ConnState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch state {
	case http.StateNew, http.StateIdle:
		if c.closing {
			_ = conn.Close()
			delete(c.unused, conn)
		} else {
			if c.unused == nil {
				c.unused = make(map[net.Conn]struct{})
			}
			c.unused[conn] = struct{}{}
		}
	default:
		delete(c.unused, conn)
	}
}

func (c *localConnections) closeUnused() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closing = true
	for conn := range c.unused {
		_ = conn.Close()
		delete(c.unused, conn)
	}
}
