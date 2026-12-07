package discovery

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Lease uses etcd's v3 JSON gateway. Its transport never inherits HTTP_PROXY.
type Lease struct {
	Endpoint, Token, Key string
	Client               *http.Client
	id                   string
	user, password       string
}

func New(endpoint, token, key string) *Lease {
	return &Lease{Endpoint: strings.TrimRight(endpoint, "/"), Token: token, Key: key, Client: &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("etcd redirect refused") }}}
}

var errUnauthorized = errors.New("etcd unauthorized")

func (l *Lease) call(ctx context.Context, path string, value, out any) error {
	err := l.callOnce(ctx, path, value, out)
	if errors.Is(err, errUnauthorized) && l.user != "" {
		if err = l.Authenticate(ctx, l.user, l.password); err != nil {
			return err
		}
		return l.callOnce(ctx, path, value, out)
	}
	return err
}
func (l *Lease) callOnce(ctx context.Context, path string, value, out any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", l.Endpoint+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if l.Token != "" {
		req.Header.Set("Authorization", l.Token)
	}
	resp, err := l.Client.Do(req)
	if err != nil {
		return fmt.Errorf("etcd unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 {
		return errUnauthorized
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("etcd request rejected")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return fmt.Errorf("invalid etcd response")
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return fmt.Errorf("invalid etcd response")
	}
	if code := string(envelope["code"]); code == "16" || code == `"16"` {
		return errUnauthorized
	}
	if envelope["error"] != nil || envelope["code"] != nil {
		return fmt.Errorf("etcd request rejected")
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}
func (l *Lease) ensureLease(ctx context.Context) error {
	if l.id == "" {
		var grant struct {
			ID string `json:"ID"`
		}
		if err := l.call(ctx, "/v3/lease/grant", map[string]any{"TTL": 300}, &grant); err != nil {
			return err
		}
		if grant.ID == "" || grant.ID == "0" {
			return fmt.Errorf("invalid lease")
		}
		l.id = grant.ID
	}
	return nil
}
func (l *Lease) Publish(ctx context.Context, value any) error {
	if err := l.ensureLease(ctx); err != nil {
		return err
	}
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	err = l.call(ctx, "/v3/kv/put", map[string]string{"key": base64.StdEncoding.EncodeToString([]byte(l.Key)), "value": base64.StdEncoding.EncodeToString(b), "lease": l.id}, nil)
	if err != nil {
		l.id = ""
	}
	return err
}
func (l *Lease) Renew(ctx context.Context) error {
	if l.id == "" {
		return fmt.Errorf("no lease")
	}
	var out struct {
		Result struct {
			TTL string `json:"TTL"`
		} `json:"result"`
	}
	err := l.call(ctx, "/v3/lease/keepalive", map[string]string{"ID": l.id}, &out)
	if err != nil || out.Result.TTL == "" || out.Result.TTL == "0" {
		l.id = ""
		return fmt.Errorf("lease lost")
	}
	return nil
}
func (l *Lease) Close(ctx context.Context) error {
	if l.id == "" {
		return nil
	}
	err := l.call(ctx, "/v3/lease/revoke", map[string]string{"ID": l.id}, nil)
	l.id = ""
	return err
}
func (l *Lease) Authenticate(ctx context.Context, user, password string) error {
	var out struct {
		Token string `json:"token"`
	}
	if user == "" || password == "" {
		return fmt.Errorf("etcd credentials required")
	}
	if err := l.callOnce(ctx, "/v3/auth/authenticate", map[string]string{"name": user, "password": password}, &out); err != nil {
		return err
	}
	if out.Token == "" {
		return fmt.Errorf("etcd token missing")
	}
	l.Token = out.Token
	l.user, l.password = user, password
	return nil
}

// Atomically replace status and instance under one lease: the consumer never
// observes a newly disabled instance alongside an old enabled status.
func (l *Lease) PublishRegistration(ctx context.Context, value any, statusKey, state string) error {
	if err := l.ensureLease(ctx); err != nil {
		return err
	}
	instance, err := json.Marshal(value)
	if err != nil {
		return err
	}
	status, err := json.Marshal(map[string]any{"schema_version": 1, "state": state, "observed_at": time.Now().UTC().Format(time.RFC3339Nano)})
	if err != nil {
		return err
	}
	put := func(key string, raw []byte) any {
		return map[string]any{"request_put": map[string]string{"key": base64.StdEncoding.EncodeToString([]byte(key)), "value": base64.StdEncoding.EncodeToString(raw), "lease": l.id}}
	}
	err = l.call(ctx, "/v3/kv/txn", map[string]any{"success": []any{put(l.Key, instance), put(statusKey, status)}}, nil)
	if err != nil {
		l.id = ""
	}
	return err
}
