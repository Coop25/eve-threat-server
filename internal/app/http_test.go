package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A server that never sends headers must not stall a caller forever.
func TestExternalClientTimesOutWaitingForHeaders(t *testing.T) {
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer ts.Close()
	defer close(release)

	c := externalClient(0)
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.ResponseHeaderTimeout <= 0 || tr.TLSHandshakeTimeout <= 0 {
		t.Fatalf("transport = %#v, want header and TLS timeouts", c.Transport)
	}
	tr.ResponseHeaderTimeout = 100 * time.Millisecond
	start := time.Now()
	resp, err := c.Get(ts.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("request to a silent server succeeded")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("gave up after %s", d)
	}
}
