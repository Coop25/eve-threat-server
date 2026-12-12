package app

import (
	"net"
	"net/http"
	"time"
)

const (
	dialTimeout           = 10 * time.Second
	tlsHandshakeTimeout   = 10 * time.Second
	responseHeaderTimeout = 30 * time.Second
)

// externalClient is the HTTP client for zKillboard, R2Z2, ESI and EVE Ref. A
// server that accepts the connection but never answers fails the request
// after responseHeaderTimeout instead of stalling a worker forever. The
// timeout ends at the response headers, so long streamed bodies (R2Z2 day
// files) are unaffected; timeout (0 = none) bounds the whole request.
func externalClient(timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = tlsHandshakeTimeout
	tr.ResponseHeaderTimeout = responseHeaderTimeout
	return &http.Client{Transport: tr, Timeout: timeout}
}
