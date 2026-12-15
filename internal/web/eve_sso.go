package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultEVEAuthorizeURL = "https://login.eveonline.com/v2/oauth/authorize"
	defaultEVETokenURL     = "https://login.eveonline.com/v2/oauth/token"
)

// eveEnabled reports whether EVE login is configured for this request.
func (a *authService) eveEnabled(r *http.Request) bool {
	return a.cfg.EVEClientID != "" && a.cfg.EVEClientSecret != "" && a.eveRedirectURL(r) != ""
}

// eveRedirectURL is the EVE redirect_uri for this request: the configured
// one, or on the LAN listener one built from the request's own Host. EVE
// accepts plain-http callbacks only for localhost, so on the LAN listener
// opened by any other name it is "" and EVE login is not offered.
func (a *authService) eveRedirectURL(r *http.Request) string {
	if isLocal(r) {
		host := strings.TrimSpace(r.Host)
		u := &url.URL{Scheme: "http", Host: host, Path: "/auth/eve/callback"}
		if !strings.EqualFold(u.Hostname(), "localhost") {
			return ""
		}
		return u.String()
	}
	return a.cfg.EVERedirectURL
}

// eveLoginURL is the EVE authorize URL. No scope is requested: the login
// only needs the character identity in the token.
func (a *authService) eveLoginURL(r *http.Request, state string) string {
	v := url.Values{}
	v.Set("response_type", "code")
	v.Set("client_id", a.cfg.EVEClientID)
	v.Set("redirect_uri", a.eveRedirectURL(r))
	v.Set("state", state)
	sep := "?"
	if strings.Contains(a.cfg.EVEAuthorizeURL, "?") {
		sep = "&"
	}
	return a.cfg.EVEAuthorizeURL + sep + v.Encode()
}

// eveExchangeCode trades an authorization code for the access token (a JWT).
func (a *authService) eveExchangeCode(ctx context.Context, code string) (string, error) {
	v := url.Values{}
	v.Set("grant_type", "authorization_code")
	v.Set("code", code)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.EVETokenURL, strings.NewReader(v.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(a.cfg.EVEClientID, a.cfg.EVEClientSecret)
	resp, err := a.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("eve token exchange failed: %s", strings.TrimSpace(string(body)))
	}
	var p struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return "", err
	}
	if strings.TrimSpace(p.AccessToken) == "" {
		return "", errors.New("eve token exchange returned no access token")
	}
	return p.AccessToken, nil
}

// parseEVEToken reads the character from an EVE access token. The token came
// straight from EVE's token endpoint over TLS in exchange for our code, so
// its signature is not checked; the claims still must name our application
// (aud), EVE (iss), a live token (exp) and a character (sub).
func parseEVEToken(token, clientID string, now time.Time) (loginProfile, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return loginProfile{}, errors.New("eve token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return loginProfile{}, errors.New("eve token payload is not base64")
	}
	var c struct {
		Sub  string          `json:"sub"`
		Name string          `json:"name"`
		Iss  string          `json:"iss"`
		Aud  json.RawMessage `json:"aud"`
		Exp  float64         `json:"exp"`
	}
	if err := json.Unmarshal(payload, &c); err != nil {
		return loginProfile{}, fmt.Errorf("eve token payload: %w", err)
	}
	if c.Iss != "https://login.eveonline.com" && c.Iss != "login.eveonline.com" {
		return loginProfile{}, fmt.Errorf("eve token issuer %q", c.Iss)
	}
	var auds []string
	var one string
	if json.Unmarshal(c.Aud, &one) == nil {
		auds = []string{one}
	} else if json.Unmarshal(c.Aud, &auds) != nil {
		return loginProfile{}, errors.New("eve token audience is malformed")
	}
	okAud := false
	for _, a := range auds {
		if clientID != "" && a == clientID {
			okAud = true
		}
	}
	if !okAud {
		return loginProfile{}, errors.New("eve token audience does not include this application")
	}
	if c.Exp <= 0 || now.Unix() >= int64(c.Exp) {
		return loginProfile{}, errors.New("eve token expired")
	}
	idStr, ok := strings.CutPrefix(c.Sub, "CHARACTER:EVE:")
	if !ok {
		return loginProfile{}, fmt.Errorf("eve token subject %q is not a character", c.Sub)
	}
	n, ok := eveID(idStr)
	if !ok {
		return loginProfile{}, fmt.Errorf("eve token subject %q has no valid character id", c.Sub)
	}
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return loginProfile{}, errors.New("eve token has no character name")
	}
	id := strconv.FormatInt(n, 10)
	return loginProfile{
		ID:        evePrefix + id,
		Name:      name,
		AvatarURL: "https://images.evetech.net/characters/" + id + "/portrait",
	}, nil
}
