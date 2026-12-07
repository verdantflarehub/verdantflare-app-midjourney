package mjclient

import (
	"context"
	"encoding/json"
	"testing"
)

type rejectedSubmit struct{ fetches, evals int }

func (f *rejectedSubmit) Fetch(context.Context, FetchReq) (FetchRes, error) {
	f.fetches++
	return FetchRes{StatusCode: 401, Body: []byte(`{}`)}, nil
}
func (f *rejectedSubmit) Eval(context.Context, string, ...any) (json.RawMessage, error) {
	f.evals++
	return json.RawMessage(`null`), nil
}
func (f *rejectedSubmit) Close() error { return nil }
func TestChannelSubmitDoesNotReauthenticateAndResend(t *testing.T) {
	f := &rejectedSubmit{}
	c := NewWithConn(f, Config{NoSubmitRetry: true})
	if _, err := c.call(context.Background(), "POST", "/api/submit-jobs", []byte(`{}`)); err == nil {
		t.Fatal("401 accepted")
	}
	if f.fetches != 1 || f.evals != 0 {
		t.Fatal("submission retried", f.fetches, f.evals)
	}
}
