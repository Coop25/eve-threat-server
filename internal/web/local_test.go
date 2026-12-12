package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// loginRedirect hits /auth/login on base and returns the redirect_uri it
// sends to Discord and whether the state cookie is Secure.
func loginRedirect(t *testing.T, c *client, base string) (redirect string, secure bool) {
	t.Helper()
	resp, err := c.Get(base + "/auth/login")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, ck := range resp.Cookies() {
		if ck.Name == stateCookieName {
			found, secure = true, ck.Secure
		}
	}
	if !found {
		t.Fatalf("no state cookie in %v", resp.Header["Set-Cookie"])
	}
	return loc.Query().Get("redirect_uri"), secure
}

func TestLocalListenerCookiesAndRedirect(t *testing.T) {
	e := newEnv(t)
	d := e.deps
	d.Auth.CookieSecure = true
	srv := NewServer(d)
	public := httptest.NewServer(srv)
	t.Cleanup(public.Close)
	lan := httptest.NewServer(MarkLocal(srv))
	t.Cleanup(lan.Close)

	redirect, secure := loginRedirect(t, e.newClient(), public.URL)
	if redirect != "http://app.test/auth/callback" || !secure {
		t.Fatalf("public listener: redirect %q secure %v, want configured URL and Secure", redirect, secure)
	}
	redirect, secure = loginRedirect(t, e.newClient(), lan.URL)
	if want := lan.URL + "/auth/callback"; redirect != want || secure {
		t.Fatalf("LAN listener: redirect %q secure %v, want %q and not Secure", redirect, secure, want)
	}

	// The whole login works over plain HTTP on the LAN listener.
	if _, err := e.st.AddUser(context.Background(), userID, true, false); err != nil {
		t.Fatal(err)
	}
	c := e.newClient()
	e.app = lan
	cb := c.login(userID)
	if cb.StatusCode != http.StatusFound || cb.Header.Get("Location") != "/" {
		t.Fatalf("callback = %d %q", cb.StatusCode, cb.Header.Get("Location"))
	}
	for _, ck := range cb.Cookies() {
		if ck.Name == sessionCookieName && ck.Secure {
			t.Fatal("LAN session cookie is Secure")
		}
	}
	if lookup, _, _ := c.me(); !lookup {
		t.Fatal("LAN login has no lookup permission")
	}
}

func TestLocalListenerIgnoresProxyHeader(t *testing.T) {
	a := newAuthService(AuthConfig{TrustedProxies: newEnv(t).deps.Auth.TrustedProxies}, nil)
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("CF-Connecting-IP", "203.0.113.9")
	if got := a.clientIP(r); got != "203.0.113.9" {
		t.Fatalf("public clientIP = %q, want the trusted header", got)
	}
	var got string
	MarkLocal(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = a.clientIP(r) })).
		ServeHTTP(httptest.NewRecorder(), r)
	if got != "127.0.0.1" {
		t.Fatalf("LAN clientIP = %q, want the peer", got)
	}
}

func TestSessionCookieSignsInUser(t *testing.T) {
	e := newEnv(t)
	u, err := e.st.AddUser(context.Background(), userID, true, false)
	if err != nil {
		t.Fatal(err)
	}
	ck, err := SessionCookie(e.deps.Auth.SessionSecret, userID, u.SessionVersion, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	c := e.newClient()
	base, _ := url.Parse(e.app.URL)
	c.Jar.SetCookies(base, []*http.Cookie{ck})
	if lookup, _, _ := c.me(); !lookup {
		t.Fatal("minted session has no lookup permission")
	}

	bad, _ := SessionCookie(strings.Repeat("x", 32), userID, u.SessionVersion, time.Now().Add(time.Hour))
	c2 := e.newClient()
	c2.Jar.SetCookies(base, []*http.Cookie{bad})
	if code, _ := c2.do("GET", "/api/me", ""); code != http.StatusUnauthorized {
		t.Fatalf("wrong-secret cookie: /api/me = %d, want 401", code)
	}
}
