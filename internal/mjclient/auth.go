package mjclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ehmo/mj/internal/mjapi"
)

// firebaseAPIKey is Midjourney's public Firebase web API key (captured live).
const firebaseAPIKey = "AIzaSyAjizp68NsH3JGUS0EyLXsChW4fN0A92tM"

const securetokenJS = `async ({apiKey, refresh}) => {
  try {
    const r = await fetch('https://securetoken.googleapis.com/v1/token?key=' + apiKey, {
      method: 'POST',
      headers: {'Content-Type': 'application/x-www-form-urlencoded'},
      body: 'grant_type=refresh_token&refresh_token=' + encodeURIComponent(refresh)
    });
    let j = {};
    try { j = await r.json(); } catch (e) {}
    return {status: r.status, id_token: j.id_token || '', refresh_token: j.refresh_token || '',
            error: (j.error && j.error.message) || ''};
  } catch (e) {
    return {status: 0, id_token: '', refresh_token: '', error: String(e)};
  }
}`

// securetokenHTTP exchanges a Firebase refresh token via Go HTTP through the
// slot's configured egress proxy, avoiding browser CSP connect-src blocks on
// logged-in /imagine pages while keeping all egress on the same proxy.
func (c *Client) securetokenHTTP(ctx context.Context, refresh string) (idToken, newRefresh string, err error) {
	u, err := url.Parse(c.cfg.Proxy)
	if err != nil {
		return "", "", fmt.Errorf("securetoken proxy url: %w", err)
	}
	client := &http.Client{
		Timeout:   20 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyURL(u)},
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://securetoken.googleapis.com/v1/token?key="+firebaseAPIKey, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("securetoken http: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var out struct {
		IDToken      string `json:"id_token"`
		RefreshToken string `json:"refresh_token"`
		Error        struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &out)
	if out.IDToken == "" {
		reason := out.Error.Message
		if reason == "" {
			reason = fmt.Sprintf("status %d", resp.StatusCode)
		}
		return "", "", &AuthError{Reason: "securetoken refused refresh token: " + reason}
	}
	if out.RefreshToken == "" {
		out.RefreshToken = refresh
	}
	return out.IDToken, out.RefreshToken, nil
}

// securetoken exchanges a Firebase refresh token for a fresh id token.
func (c *Client) securetoken(ctx context.Context, refresh string) (idToken, newRefresh string, err error) {
	if c.cfg.Proxy != "" {
		return c.securetokenHTTP(ctx, refresh)
	}
	var out struct {
		Status       int    `json:"status"`
		IDToken      string `json:"id_token"`
		RefreshToken string `json:"refresh_token"`
		Error        string `json:"error"`
	}
	raw, err := c.conn.Eval(ctx, securetokenJS, map[string]any{"apiKey": firebaseAPIKey, "refresh": refresh})
	if err != nil {
		return "", "", fmt.Errorf("securetoken eval: %w", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", "", fmt.Errorf("securetoken decode: %w", err)
	}
	if out.IDToken == "" {
		reason := out.Error
		if reason == "" {
			reason = fmt.Sprintf("status %d", out.Status)
		}
		return "", "", &AuthError{Reason: "securetoken refused refresh token: " + reason}
	}
	if out.RefreshToken == "" {
		out.RefreshToken = refresh
	}
	return out.IDToken, out.RefreshToken, nil
}

type fbCookie struct {
	Type         string `json:"type"`
	IDToken      string `json:"idToken"`
	RefreshToken string `json:"refreshToken"`
}

type fbLoginBody struct {
	Type   string   `json:"type"`
	Cookie fbCookie `json:"cookie"`
}

const pageAuthUserJS = `async () => {
  const findAuthUser = (obj, depth = 0) => {
    if (!obj || typeof obj !== 'object' || depth > 6) return null;
    if (obj.authUser && typeof obj.authUser === 'object' && (obj.authUser.id || obj.authUser.profile?.user_id)) return obj.authUser;
    if ((obj.id || obj.profile?.user_id) && (obj.abilities || obj.websocketToken)) return obj;
    for (const k of Object.keys(obj)) {
      const hit = findAuthUser(obj[k], depth + 1);
      if (hit) return hit;
    }
    return null;
  };
  try {
    const hit = findAuthUser(window.__NEXT_DATA__);
    if (hit) return JSON.stringify({status: true, authUser: hit});
  } catch (e) {}
  const scanText = (text) => {
    if (!text) return null;
    const needles = ['"authUser":', '\\"authUser\\":'];
    for (const needle of needles) {
      let idx = text.indexOf(needle);
      while (idx !== -1) {
        const isEsc = needle.startsWith('\\');
        let s = text.slice(idx + needle.length);
        if (isEsc) s = s.replace(/\\"/g, '"').replace(/\\\\/g, '\\');
        const start = s.indexOf('{');
        if (start !== -1) {
          let depth = 0, inStr = false, esc = false;
          for (let i = start; i < s.length && i < start + 65536; i++) {
            const ch = s[i];
            if (inStr) {
              if (esc) esc = false;
              else if (ch === '\\\\') esc = true;
              else if (ch === '"') inStr = false;
            } else {
              if (ch === '"') inStr = true;
              else if (ch === '{') depth++;
              else if (ch === '}') {
                depth--;
                if (depth === 0) {
                  try {
                    const parsed = JSON.parse(s.slice(start, i + 1));
                    if (parsed && (parsed.id || parsed.profile?.user_id)) return parsed;
                  } catch (e) {}
                  break;
                }
              }
            }
          }
        }
        idx = text.indexOf(needle, idx + needle.length);
      }
    }
    return null;
  };
  try {
    for (const sc of document.querySelectorAll('script')) {
      const hit = scanText(sc.textContent || '');
      if (hit) return JSON.stringify({status: true, authUser: hit});
    }
  } catch (e) {}
  try {
    const r = await fetch('/imagine', {credentials: 'include'});
    if (r.ok) {
      const html = await r.text();
      const hit = scanText(html);
      if (hit) return JSON.stringify({status: true, authUser: hit});
    }
  } catch (e) {}
  return "";
}`

// firebaseLogin POSTs /api/firebase-login inside the browser (establishing the
// MJ session cookie in the context) and returns the parsed authUser. Uses api
// directly to avoid the call() 401 re-auth recursion.
func (c *Client) firebaseLogin(ctx context.Context, idToken, refresh string) (mjapi.Account, error) {
	body, _ := json.Marshal(fbLoginBody{
		Type:   "firebase",
		Cookie: fbCookie{Type: "firebase", IDToken: idToken, RefreshToken: refresh},
	})
	status, b, err := c.api(ctx, http.MethodPost, "/api/firebase-login", body)
	if err != nil {
		return mjapi.Account{}, fmt.Errorf("firebase-login: %w", err)
	}
	if status != http.StatusOK {
		return mjapi.Account{}, &APIError{Status: status, Path: "/api/firebase-login", Body: preview(b)}
	}
	acct, err := mjapi.ParseAuthUser(b)
	if err == nil {
		return acct, nil
	}
	for _, fallbackPath := range []string{"/api/auth-user", "/api/app/auth-user", "/api/auth/session"} {
		st2, b2, err2 := c.api(ctx, http.MethodGet, fallbackPath, nil)
		if err2 == nil && st2 == http.StatusOK {
			if acct2, err3 := mjapi.ParseAuthUser(b2); err3 == nil {
				return acct2, nil
			}
		}
	}
	if raw, err2 := c.conn.Eval(ctx, pageAuthUserJS); err2 == nil {
		var jsJSON string
		if json.Unmarshal(raw, &jsJSON) == nil && jsJSON != "" {
			if acct2, err3 := mjapi.ParseAuthUser([]byte(jsJSON)); err3 == nil {
				return acct2, nil
			}
		}
	}
	return mjapi.Account{}, err
}

// EnsureSession (re)establishes the MJ session: fetch refresh token → securetoken
// → firebase-login → cache authUser. Persists a rotated refresh token to the
// CredStore when one is configured.
//
// It is serialized by authMu so concurrent 401 retries don't run the token
// exchange twice (which can invalidate a rotated refresh token mid-flight). A
// caller that arrives just after another goroutine refreshed returns immediately
// rather than re-exchanging.
func (c *Client) EnsureSession(ctx context.Context) error {
	c.authMu.Lock()
	defer c.authMu.Unlock()
	c.mu.Lock()
	fresh := c.acct != nil && time.Since(c.authedAt) < 10*time.Second
	c.mu.Unlock()
	if fresh {
		return nil
	}

	refresh, err := c.refreshToken(ctx)
	if err != nil {
		return err
	}
	idToken, newRefresh, err := c.securetoken(ctx, refresh)
	if err != nil {
		return err
	}
	acct, err := c.firebaseLogin(ctx, idToken, newRefresh)
	if err != nil {
		return err
	}
	effective := newRefresh
	if effective == "" {
		effective = refresh
	}
	c.mu.Lock()
	c.acct = &acct
	c.authedAt = time.Now()
	c.curRefresh = effective
	c.mu.Unlock()
	if newRefresh != "" && newRefresh != refresh && c.cfg.Creds != nil {
		_ = c.cfg.Creds.Set(ctx, newRefresh) // best-effort rotation persistence
	}
	return nil
}

// CurrentRefreshToken returns the refresh token most recently validated by
// EnsureSession (post-rotation). Empty until a session is established.
func (c *Client) CurrentRefreshToken() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.curRefresh
}

// invalidateSession clears the cached account so the next call re-authenticates.
// Called when an auth-dependent request fails after a re-auth attempt.
func (c *Client) invalidateSession() {
	c.mu.Lock()
	c.acct = nil
	c.authedAt = time.Time{}
	c.mu.Unlock()
}

// refreshToken resolves the Firebase refresh token: explicit config →
// CredStore → the persistent profile's Firebase IndexedDB.
func (c *Client) refreshToken(ctx context.Context) (string, error) {
	if c.cfg.RefreshToken != "" {
		return c.cfg.RefreshToken, nil
	}
	if c.cfg.Creds != nil {
		if tok, err := c.cfg.Creds.Get(ctx); err == nil && tok != "" {
			return tok, nil
		}
	}
	tok, err := c.refreshFromIndexedDB(ctx)
	if err != nil {
		return "", err
	}
	if tok == "" {
		return "", &AuthError{Reason: "no refresh token (run `mj login` first)"}
	}
	return tok, nil
}

const idbRefreshJS = `async () => {
  const open = () => new Promise((res, rej) => {
    const r = indexedDB.open('firebaseLocalStorageDb');
    r.onsuccess = () => res(r.result); r.onerror = () => rej(r.error);
  });
  let db;
  try { db = await open(); } catch (e) { return ""; }
  if (!db.objectStoreNames || !db.objectStoreNames.contains('firebaseLocalStorage')) {
    try { db.close(); } catch (e) {}
    return "";
  }
  let rows = [];
  try {
    rows = await new Promise((res, rej) => {
      const ga = db.transaction('firebaseLocalStorage', 'readonly')
        .objectStore('firebaseLocalStorage').getAll();
      ga.onsuccess = () => res(ga.result); ga.onerror = () => rej(ga.error);
    });
  } catch (e) {
    try { db.close(); } catch (e2) {}
    return "";
  }
  try { db.close(); } catch (e) {}
  for (const row of rows) {
    const v = (row && row.value) ? row.value : row;
    const u = (v && v.value) ? v.value : v;
    if (u && u.stsTokenManager && u.stsTokenManager.refreshToken) return u.stsTokenManager.refreshToken;
  }
  return "";
}`

// ReadRefreshToken returns the Firebase refresh token from the parked page's
// IndexedDB (populated after an interactive login). Empty string if not logged in.
func (c *Client) ReadRefreshToken(ctx context.Context) (string, error) {
	return c.refreshFromIndexedDB(ctx)
}

// refreshFromIndexedDB reads the Firebase refresh token from the parked page's
// IndexedDB (origin midjourney.com). Populated after an interactive login.
func (c *Client) refreshFromIndexedDB(ctx context.Context) (string, error) {
	raw, err := c.conn.Eval(ctx, idbRefreshJS)
	if err != nil {
		return "", fmt.Errorf("read firebase IndexedDB: %w", err)
	}
	var tok string
	_ = json.Unmarshal(raw, &tok)
	return tok, nil
}
