package mjclient

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	gomoufox "github.com/ehmo/gomoufox"
)

// FetchReq is an in-browser fetch request (to www.midjourney.com/api/* or CDN).
type FetchReq struct {
	URL      string            `json:"url"`
	Method   string            `json:"method"`
	Headers  map[string]string `json:"headers"`
	Body     []byte            `json:"body"`
	MaxBytes int               `json:"max_bytes"`
}

// FetchRes is the result of an in-browser fetch.
type FetchRes struct {
	StatusCode int    `json:"status_code"`
	Body       []byte `json:"body"`
	Truncated  bool   `json:"truncated"`
}

// pageConn is the minimal browser transport the Client needs. It is satisfied by
// a local gomoufox page (own-browser) or a remote daemon page (warm shared
// browser over a socket). All Cloudflare-gated traffic flows through it.
type pageConn interface {
	// Fetch runs fetch() inside the browser page context.
	Fetch(ctx context.Context, req FetchReq) (FetchRes, error)
	// Eval runs a JS function inside the page and returns its JSON result.
	Eval(ctx context.Context, expr string, args ...any) (json.RawMessage, error)
	// Close releases the transport (and, for local, the browser).
	Close() error
}

// localPageConn drives a gomoufox page in this process.
type localPageConn struct {
	br       *gomoufox.Browser
	page     parkedPage
	mu       sync.Mutex
	closed   bool
	rebuilds atomic.Uint64
	newPage  func(context.Context) (parkedPage, error)
}

type parkedPage interface {
	EvaluateIntoJSON(context.Context, string, any, ...any) error
	FetchBytesWithOptions(context.Context, string, string, map[string]string, []byte, gomoufox.FetchBytesOptions) (gomoufox.FetchBytesResult, error)
	Goto(context.Context, string, ...gomoufox.GotoOption) (*gomoufox.Response, error)
}

// Caller holds mu across the check and operation: concurrent readers cannot
// replace each other's automation page. A failed business request is NOT retried.
func (l *localPageConn) ensureParked(ctx context.Context) error {
	if l.closed {
		return fmt.Errorf("browser closed")
	}
	var origin string
	if l.page != nil && l.page.EvaluateIntoJSON(ctx, "() => location.origin", &origin) == nil && origin == apiBase {
		return nil
	}
	var page parkedPage
	var err error
	if l.newPage != nil {
		page, err = l.newPage(ctx)
	} else {
		page, err = l.br.NewPage(ctx)
	}
	if err != nil {
		return err
	}
	if _, err = page.Goto(ctx, apiBase+"/imagine", gomoufox.WaitUntil("domcontentloaded"), gomoufox.WithTimeout(60*time.Second)); err != nil {
		if _, err = page.Goto(ctx, apiBase+"/imagine", gomoufox.WaitUntil("commit"), gomoufox.WithTimeout(30*time.Second)); err != nil {
			return err
		}
	}
	l.page = page
	l.rebuilds.Add(1)
	return nil
}

func (c *Client) PageRebuilds() uint64 {
	if l, ok := c.conn.(*localPageConn); ok {
		return l.rebuilds.Load()
	}
	return 0
}

func (l *localPageConn) Fetch(ctx context.Context, req FetchReq) (FetchRes, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ensureParked(ctx); err != nil {
		return FetchRes{}, err
	}
	r, err := l.page.FetchBytesWithOptions(ctx, req.URL, req.Method, req.Headers, req.Body,
		gomoufox.FetchBytesOptions{MaxBytes: req.MaxBytes})
	return FetchRes{StatusCode: r.StatusCode, Body: r.Body, Truncated: r.Truncated}, err
}

func (l *localPageConn) Eval(ctx context.Context, expr string, args ...any) (json.RawMessage, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ensureParked(ctx); err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := l.page.EvaluateIntoJSON(ctx, expr, &raw, args...); err != nil {
		return nil, err
	}
	return raw, nil
}

func (l *localPageConn) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.br != nil {
		l.br.Close()
	}
	return nil
}
