package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// errLinkWire is a read refused because the checks of a lookup have read
// all they may: this reader's own limit, and no fault of a record.
var errLinkWire = errors.New("the link checks of this lookup have read their budget")

// wireBudget is what the link checks of one lookup may still read off the
// network, counted where the bytes arrive: every byte a connection to a
// host yields, the handshake and the headers with the answers. A linked
// record is one a link chose and a host may send what it likes, so the
// bound is on the reading, not on what an answer says of itself.
type wireBudget struct {
	// total is what is left to the lookup, check what is left to the
	// check under way.
	total, check atomic.Int64
}

func newWireBudget(total int) *wireBudget {
	w := &wireBudget{}
	w.total.Store(int64(total))
	return w
}

// begin starts a check with at most per bytes of what is left.
func (w *wireBudget) begin(per int) { w.check.Store(min(int64(per), max(w.total.Load(), 0))) }

// left is what the check under way may still read.
func (w *wireBudget) left() int64 { return max(min(w.total.Load(), w.check.Load()), 0) }

// spent reports the lookup's budget gone.
func (w *wireBudget) spent() bool { return w.total.Load() <= 0 }

// client is an HTTP client whose connections read through the budget.
func (w *wireBudget) client() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{Timeout: 10 * time.Second}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &wireConn{Conn: c, w: w}, nil
	}
	return &http.Client{Transport: t}
}

// wireConn reads no byte the budget does not have.
type wireConn struct {
	net.Conn
	w *wireBudget
}

func (c *wireConn) Read(p []byte) (int, error) {
	left := c.w.left()
	if left <= 0 {
		return 0, errLinkWire
	}
	if int64(len(p)) > left {
		p = p[:left]
	}
	n, err := c.Conn.Read(p)
	c.w.total.Add(-int64(n))
	c.w.check.Add(-int64(n))
	return n, err
}
