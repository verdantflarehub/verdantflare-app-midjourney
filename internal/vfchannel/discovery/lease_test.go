package discovery

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLeasePublishRenewRevoke(t *testing.T) {
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[r.URL.Path]++
		if r.Header.Get("Authorization") != "test" {
			t.Error("credential missing")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v3/lease/grant":
			w.Write([]byte(`{"ID":"123"}`))
		case "/v3/lease/keepalive":
			w.Write([]byte(`{"result":{"TTL":"300"}}`))
		default:
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("invalid request")
			}
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	l := New(srv.URL, "test", "/channels/test")
	if l.Client.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("inherited proxy")
	}
	ctx := context.Background()
	if err := l.Publish(ctx, map[string]any{"state": "disabled"}); err != nil {
		t.Fatal(err)
	}
	if err := l.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(ctx); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v3/lease/grant", "/v3/kv/put", "/v3/lease/keepalive", "/v3/lease/revoke"} {
		if calls[path] != 1 {
			t.Fatal(path, calls)
		}
	}
}

func TestRegistrationMatchesConsumerAndRenewsAuthentication(t *testing.T) {
	var auths, puts int
	values := map[string]map[string]any{}
	leases := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.URL.Path == "/v3/auth/authenticate" {
			auths++
			fmt.Fprintf(w, `{"token":"token%d"}`, auths)
			return
		}
		if r.Header.Get("Authorization") == "token1" {
			w.WriteHeader(401)
			w.Write([]byte(`{"code":16}`))
			return
		}
		switch r.URL.Path {
		case "/v3/lease/grant":
			w.Write([]byte(`{"ID":"42"}`))
		case "/v3/kv/txn":
			for _, operation := range body["success"].([]any) {
				put := operation.(map[string]any)["request_put"].(map[string]any)
				puts++
				key, _ := base64.StdEncoding.DecodeString(put["key"].(string))
				raw, _ := base64.StdEncoding.DecodeString(put["value"].(string))
				var value map[string]any
				if err := json.Unmarshal(raw, &value); err != nil {
					t.Error(err)
				}
				values[string(key)] = value
				leases[string(key)] = put["lease"].(string)
			}
			w.Write([]byte(`{"succeeded":true}`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	base := "/verdantflare/channels/v1/test/midjourney/"
	l := New(srv.URL, "", base+"instances/pod")
	ctx := context.Background()
	if err := l.Authenticate(ctx, "user", "password"); err != nil {
		t.Fatal(err)
	}
	instance := map[string]any{"schema_version": 1, "service_identity": "midjourney", "generation": 1, "execution_url": "http://midjourney-channel.svc.cluster.local:8000", "capabilities": []any{map[string]any{"capability_id": "mj.v8_2.generate", "execution_state": "enabled"}}}
	if err := l.PublishRegistration(ctx, instance, base+"status", "enabled"); err != nil {
		t.Fatal(err)
	}
	if auths != 2 || puts != 2 || leases[base+"status"] != "42" || leases[base+"instances/pod"] != "42" {
		t.Fatal(auths, puts, leases)
	}
	status := values[base+"status"]
	if status["state"] != "enabled" {
		t.Fatal(status)
	}
	observed, err := time.Parse(time.RFC3339Nano, status["observed_at"].(string))
	if err != nil || time.Since(observed) > time.Second {
		t.Fatal(observed, err)
	}
	got := values[base+"instances/pod"]
	if got["service_identity"] != "midjourney" || got["generation"] != float64(1) || len(got["capabilities"].([]any)) != 1 {
		t.Fatal(got)
	}
}
