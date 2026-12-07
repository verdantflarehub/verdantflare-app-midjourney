package proxy

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Policy struct {
	Default          string
	Hosts            []string
	MinPort, MaxPort int
}

func (p Policy) Validate(raw string) (*url.URL, error) {
	if raw == "" {
		raw = p.Default
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return nil, fmt.Errorf("invalid proxy")
	}
	port, e := strconv.Atoi(u.Port())
	if (u.Scheme != "http" && u.Scheme != "socks5") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || u.Opaque != "" || e != nil || port < p.MinPort || port > p.MaxPort || net.ParseIP(u.Hostname()) != nil {
		return nil, fmt.Errorf("invalid proxy")
	}
	for _, h := range p.Hosts {
		if u.Hostname() == h && strings.HasSuffix(h, ".svc.cluster.local") {
			return u, nil
		}
	}
	return nil, fmt.Errorf("proxy host not allowed")
}

// Probe only dials the validated proxy endpoint. There is no direct fallback.
func (p Policy) Probe(ctx context.Context, raw string) error {
	u, err := p.Validate(raw)
	if err != nil {
		return err
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return fmt.Errorf("proxy unavailable")
	}
	return c.Close()
}
