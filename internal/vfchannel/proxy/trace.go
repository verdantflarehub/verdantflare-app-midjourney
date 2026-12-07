package proxy

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

type Trace struct {
	IP     string `json:"ip"`
	Region string `json:"region"`
}

func (p Policy) Trace(ctx context.Context, raw string) (Trace, error) {
	u, err := p.Validate(raw)
	if err != nil {
		return Trace{}, err
	}
	transport := &http.Transport{Proxy: http.ProxyURL(u), TLSHandshakeTimeout: 10 * time.Second}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("trace redirect refused") }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.cloudflare.com/cdn-cgi/trace", nil)
	if err != nil {
		return Trace{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return Trace{}, fmt.Errorf("proxy trace unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return Trace{}, fmt.Errorf("proxy trace rejected")
	}
	var trace Trace
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 8193))
	for scanner.Scan() {
		k, v, ok := strings.Cut(scanner.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "ip":
			trace.IP = v
		case "loc":
			trace.Region = v
		}
	}
	if scanner.Err() != nil || net.ParseIP(trace.IP) == nil || len(trace.Region) != 2 {
		return Trace{}, fmt.Errorf("invalid proxy trace")
	}
	return trace, nil
}
