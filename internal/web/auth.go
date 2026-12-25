package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Coop25/eve-threat-server/internal/trustedproxy"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

const (
	sessionCookieName = "ets_session"
	stateCookieName   = "ets_oauth_state"
	returnCookieName  = "ets_return"

	defaultSessionDuration = 7 * 24 * time.Hour
	stateTTL               = 10 * time.Minute
	// returnTTL bounds how long a signed-out visitor's wanted page is kept
	// while they log in.
	returnTTL = 10 * time.Minute

	defaultAuthorizeURL = "https://discord.com/oauth2/authorize"
	defaultTokenURL     = "https://discord.com/api/oauth2/token"
	defaultUserURL      = "https://discord.com/api/users/@me"
)

// AuthConfig configures Discord login and sessions. The three Discord URLs
// default to the real endpoints and are overridden in tests.
type AuthConfig struct {
	ClientID      string
	ClientSecret  string
	RedirectURL   string
	SessionSecret string
	// SuperAdminUserIDs always have every permission and cannot be removed
	// or demoted through the API.
	SuperAdminUserIDs []string
	CookieSecure      bool
	SessionDuration   time.Duration

	AuthorizeURL string
	TokenURL     string
	UserURL      string
	HTTPClient   *http.Client

	// EVE Online SSO, the second login. The two URLs default to the real
	// endpoints and are overridden in tests. No scopes are requested.
	EVEClientID     string
	EVEClientSecret string
	EVERedirectURL  string
	EVEAuthorizeURL string
	EVETokenURL     string

	// TrustedProxies are the peers whose ClientIPHeader (default
	// CF-Connecting-IP) is believed when rate limiting auth routes.
	TrustedProxies *trustedproxy.Set
	ClientIPHeader string
}

// Session is the signed-in user for the current request.
type Session struct {
	// UserID is the account; LoginID is the login used to sign in (the
	// account's own ID or one of its linked logins).
	UserID         string
	LoginID        string
	Username       string
	AvatarURL      string
	CanLookup      bool
	CanManageUsers bool
	CanReadAPI     bool
	IsSuperAdmin   bool
}

type sessionCtxKey struct{}

// SessionFrom returns the request's session, if any.
func SessionFrom(ctx context.Context) (Session, bool) {
	s, ok := ctx.Value(sessionCtxKey{}).(Session)
	return s, ok
}

type discordProfile struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	GlobalName string `json:"global_name"`
	Avatar     string `json:"avatar"`
}

// loginProfile is who a provider says just signed in. ID is the app's user ID
// (a Discord snowflake or eve:<characterID>).
type loginProfile struct {
	ID, Name, AvatarURL string
}

type sessionClaims struct {
	Subject string `json:"sub"`
	// Login is the login used, when it is not Subject itself (a linked login).
	Login          string `json:"login,omitempty"`
	Username       string `json:"username"`
	AvatarURL      string `json:"avatar_url"`
	SessionVersion int64  `json:"sv"`
	IssuedAt       int64  `json:"iat"`
	ExpiresAt      int64  `json:"exp"`
}

// errSessionStore reports that revocation state could not be checked, as
// opposed to the session being invalid.
var errSessionStore = errors.New("session store unavailable")

type authService struct {
	cfg    AuthConfig
	secret []byte
	client *http.Client
	users  UserStore
	admins map[string]bool
}

// UserStore is the slice of the store the web layer needs.
type UserStore interface {
	GetUser(ctx context.Context, userID string) (store.User, bool, error)
	ListUsers(ctx context.Context) ([]store.User, error)
	AddUser(ctx context.Context, userID string, canLookup, canManage bool) (store.User, error)
	RemoveUser(ctx context.Context, userID string) error
	BumpSessionVersion(ctx context.Context, userID string) error
	TouchUser(ctx context.Context, d store.DiscordUser) (store.User, bool, error)
	EnsureUser(ctx context.Context, userID string) error
	PatchUserPermissions(ctx context.Context, userID string, p store.PermissionPatch) (store.User, error)
	RecordAccessRequest(ctx context.Context, d store.DiscordUser) error
	ListAccessRequests(ctx context.Context) ([]store.AccessRequest, error)
	DismissAccessRequest(ctx context.Context, userID string) error
	TouchLinkedLogin(ctx context.Context, d store.DiscordUser) (store.User, bool, error)
	AccountForLogin(ctx context.Context, loginID string) (string, bool, error)
	ListLogins(ctx context.Context, userID string) ([]store.Login, error)
	AllLogins(ctx context.Context) (map[string][]store.Login, error)
	LinkLogin(ctx context.Context, accountID string, d store.DiscordUser) (store.LinkResult, error)
	UnlinkLogin(ctx context.Context, accountID, loginID string) error
}

func newAuthService(cfg AuthConfig, users UserStore) *authService {
	if cfg.AuthorizeURL == "" {
		cfg.AuthorizeURL = defaultAuthorizeURL
	}
	if cfg.TokenURL == "" {
		cfg.TokenURL = defaultTokenURL
	}
	if cfg.UserURL == "" {
		cfg.UserURL = defaultUserURL
	}
	if cfg.EVEAuthorizeURL == "" {
		cfg.EVEAuthorizeURL = defaultEVEAuthorizeURL
	}
	if cfg.EVETokenURL == "" {
		cfg.EVETokenURL = defaultEVETokenURL
	}
	if cfg.SessionDuration <= 0 {
		cfg.SessionDuration = defaultSessionDuration
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	admins := map[string]bool{}
	for _, id := range cfg.SuperAdminUserIDs {
		if id = strings.TrimSpace(id); id != "" {
			if !validUserID(id) {
				log.Printf("auth: ETS_SUPER_ADMIN_USER_IDS entry %q is not a valid user ID (EVE characters must be written as eve:<characterID>)", id)
			}
			admins[id] = true
		}
	}
	return &authService{
		cfg: cfg, secret: []byte(cfg.SessionSecret), client: client, users: users,
		admins: admins,
	}
}

func (a *authService) enabled(r *http.Request) bool {
	return a.cfg.ClientID != "" && a.cfg.ClientSecret != "" && a.redirectURL(r) != ""
}

// redirectURL is the OAuth redirect_uri for this request: the configured one,
// or on the LAN listener one built from the request's own Host.
func (a *authService) redirectURL(r *http.Request) string {
	if isLocal(r) {
		return (&url.URL{Scheme: "http", Host: strings.TrimSpace(r.Host), Path: "/auth/callback"}).String()
	}
	return a.cfg.RedirectURL
}

// cookieSecure is the Secure attribute for this request's cookies: never on
// the plain-HTTP LAN listener, otherwise as configured.
func (a *authService) cookieSecure(r *http.Request) bool {
	return a.cfg.CookieSecure && !isLocal(r)
}

func (a *authService) isSuperAdmin(userID string) bool { return a.admins[userID] }

// anySuperAdmin reports whether the account or any of its linked logins is a
// configured super-admin.
func (a *authService) anySuperAdmin(accountID string, logins []store.Login) bool {
	if a.admins[accountID] {
		return true
	}
	for _, l := range logins {
		if a.admins[l.LoginID] {
			return true
		}
	}
	return false
}

// accountSuperAdmin is anySuperAdmin with the account's logins read from the
// store (only when any super-admin is configured).
func (a *authService) accountSuperAdmin(ctx context.Context, accountID string) (bool, error) {
	if a.admins[accountID] || len(a.admins) == 0 {
		return a.admins[accountID], nil
	}
	logins, err := a.users.ListLogins(ctx, accountID)
	if err != nil {
		return false, err
	}
	return a.anySuperAdmin(accountID, logins), nil
}

func (a *authService) loginURL(r *http.Request, state string) string {
	v := url.Values{}
	v.Set("client_id", a.cfg.ClientID)
	v.Set("redirect_uri", a.redirectURL(r))
	v.Set("response_type", "code")
	v.Set("scope", "identify")
	v.Set("state", state)
	sep := "?"
	if strings.Contains(a.cfg.AuthorizeURL, "?") {
		sep = "&"
	}
	return a.cfg.AuthorizeURL + sep + v.Encode()
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (a *authService) mac(input string, enc func([]byte) string) string {
	m := hmac.New(sha256.New, a.secret)
	m.Write([]byte(input))
	return enc(m.Sum(nil))
}

func (a *authService) signedValue(v string) string { return v + "." + a.mac(v, hex.EncodeToString) }

func (a *authService) verifySignedValue(signed string) (string, bool) {
	dot := strings.LastIndexByte(signed, '.')
	if dot < 0 {
		return "", false
	}
	v := signed[:dot]
	if !hmac.Equal([]byte(signed[dot+1:]), []byte(a.mac(v, hex.EncodeToString))) {
		return "", false
	}
	return v, true
}

func (a *authService) setCookie(w http.ResponseWriter, r *http.Request, name, value string, expires time.Time) {
	http.SetCookie(w, newCookie(name, value, a.cookieSecure(r), expires))
}

// newCookie is the app's cookie shape; the value is stored base64url-encoded.
func newCookie(name, value string, secure bool, expires time.Time) *http.Cookie {
	return &http.Cookie{
		Name: name, Value: base64.RawURLEncoding.EncodeToString([]byte(value)),
		Path: "/", HttpOnly: true, Secure: secure,
		SameSite: http.SameSiteLaxMode, Expires: expires,
	}
}

// SessionCookie signs a session for userID with the session secret, exactly
// as a completed Discord login would. sessionVersion must be the user's
// current version (store.User.SessionVersion) or the session is rejected.
// It exists for tools and end-to-end tests that hold the secret.
func SessionCookie(secret, userID string, sessionVersion int64, expires time.Time) (*http.Cookie, error) {
	if len(secret) == 0 || strings.TrimSpace(userID) == "" {
		return nil, errors.New("secret and user id are required")
	}
	a := &authService{secret: []byte(secret)}
	tok, err := a.issueToken(sessionClaims{
		Subject: userID, SessionVersion: sessionVersion,
		IssuedAt: time.Now().Unix(), ExpiresAt: expires.Unix(),
	})
	if err != nil {
		return nil, err
	}
	return newCookie(sessionCookieName, tok, false, expires), nil
}

func (a *authService) clearCookie(w http.ResponseWriter, r *http.Request, name string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Path: "/", HttpOnly: true, Secure: a.cookieSecure(r),
		SameSite: http.SameSiteLaxMode, MaxAge: -1, Expires: time.Unix(0, 0),
	})
}

func (a *authService) readCookie(r *http.Request, name string) (string, bool) {
	c, err := r.Cookie(name)
	if err != nil {
		return "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// newState returns a fresh OAuth state and the signed cookie value that
// binds it to this browser. The cookie carries the nonce and its expiry under
// the HMAC, so no server-side state exists to exhaust or lose on restart.
func (a *authService) newState() (state, cookie string, err error) {
	state, err = randomToken(32)
	if err != nil {
		return "", "", err
	}
	exp := time.Now().Add(stateTTL).Unix()
	return state, a.signedValue(state + "|" + strconv.FormatInt(exp, 10)), nil
}

// checkState verifies the callback's state against the signed state cookie
// (matching nonce, unexpired). The handler clears the cookie either way, so a
// browser cannot reuse it.
func (a *authService) checkState(r *http.Request) bool {
	q := strings.TrimSpace(r.URL.Query().Get("state"))
	if q == "" {
		return false
	}
	signed, ok := a.readCookie(r, stateCookieName)
	if !ok {
		return false
	}
	v, ok := a.verifySignedValue(signed)
	if !ok {
		return false
	}
	nonce, expStr, ok := strings.Cut(v, "|")
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if !ok || err != nil || time.Now().Unix() >= exp {
		return false
	}
	return hmac.Equal([]byte(nonce), []byte(q))
}

func (a *authService) issueToken(c sessionClaims) (string, error) {
	h, err := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	p, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	in := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(p)
	return in + "." + a.mac(in, base64.RawURLEncoding.EncodeToString), nil
}

func (a *authService) parseToken(token string) (sessionClaims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return sessionClaims{}, false
	}
	want := a.mac(parts[0]+"."+parts[1], base64.RawURLEncoding.EncodeToString)
	if !hmac.Equal([]byte(parts[2]), []byte(want)) {
		return sessionClaims{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return sessionClaims{}, false
	}
	var c sessionClaims
	if json.Unmarshal(payload, &c) != nil || strings.TrimSpace(c.Subject) == "" ||
		c.ExpiresAt <= 0 || time.Now().Unix() >= c.ExpiresAt {
		return sessionClaims{}, false
	}
	return c, true
}

// completeLogin records the profile and returns the session cookie
// token plus whether the user has access. An unknown user still gets a
// session (version 0) so the access-needed page can show their ID, but no
// permissions.
func (a *authService) completeLogin(ctx context.Context, p loginProfile) (token string, expires time.Time, u store.User, known bool, err error) {
	name, avatar := p.Name, p.AvatarURL
	// A linked login signs in as its account.
	u, linked, err := a.users.TouchLinkedLogin(ctx, store.DiscordUser{ID: p.ID, Username: name, AvatarURL: avatar})
	if err != nil {
		return "", time.Time{}, u, false, err
	}
	if linked {
		expires = time.Now().Add(a.cfg.SessionDuration)
		token, err = a.issueToken(sessionClaims{
			Subject: u.UserID, Login: p.ID, Username: u.Username, AvatarURL: u.AvatarURL,
			SessionVersion: u.SessionVersion, IssuedAt: time.Now().Unix(), ExpiresAt: expires.Unix(),
		})
		return token, expires, u, true, err
	}
	// Super-admin permissions come from configuration, but a version-tracking
	// row (no permissions of its own) lets logout and bumps revoke sessions.
	if a.isSuperAdmin(p.ID) {
		if err = a.users.EnsureUser(ctx, p.ID); err != nil {
			return "", time.Time{}, u, false, err
		}
	}
	u, known, err = a.users.TouchUser(ctx, store.DiscordUser{ID: p.ID, Username: name, AvatarURL: avatar})
	if err != nil {
		return "", time.Time{}, u, false, err
	}
	var sv int64
	if known {
		sv = u.SessionVersion
	} else if !a.isSuperAdmin(p.ID) {
		// Listed for admins to add. Best effort: the sign-in itself works
		// without it, and the person can still send their ID by hand.
		if rerr := a.users.RecordAccessRequest(ctx, store.DiscordUser{ID: p.ID, Username: name, AvatarURL: avatar}); rerr != nil {
			log.Printf("record access request for %s: %v", p.ID, rerr)
		}
	}
	expires = time.Now().Add(a.cfg.SessionDuration)
	token, err = a.issueToken(sessionClaims{
		Subject: p.ID, Username: name, AvatarURL: avatar, SessionVersion: sv,
		IssuedAt: time.Now().Unix(), ExpiresAt: expires.Unix(),
	})
	return token, expires, u, known, err
}

// profile is the login identity for this Discord user.
func (d discordProfile) profile() loginProfile {
	name := strings.TrimSpace(d.GlobalName)
	if name == "" {
		name = d.Username
	}
	avatar := ""
	if d.Avatar != "" {
		avatar = "https://cdn.discordapp.com/avatars/" + d.ID + "/" + d.Avatar + ".png"
	}
	return loginProfile{ID: d.ID, Name: name, AvatarURL: avatar}
}

// resolveSession validates the session cookie against the database on every
// request (no cache, so permission changes, logout and removal apply on the
// very next request). A token for a user with no row (version 0) is a
// no-permission session unless the user is a super-admin; a token whose
// version no longer matches the row is rejected.
func (a *authService) resolveSession(r *http.Request) (Session, bool, error) {
	raw, ok := a.readCookie(r, sessionCookieName)
	if !ok {
		return Session{}, false, nil
	}
	c, ok := a.parseToken(raw)
	if !ok {
		return Session{}, false, nil
	}
	rec, found, err := a.users.GetUser(r.Context(), c.Subject)
	if err != nil {
		return Session{}, false, fmt.Errorf("%w: %v", errSessionStore, err)
	}
	login := c.Login
	if login == "" {
		login = c.Subject
	}
	s := Session{UserID: c.Subject, LoginID: login, Username: c.Username, AvatarURL: c.AvatarURL}
	superAdmin := a.isSuperAdmin(c.Subject)
	if found {
		if rec.SessionVersion <= 0 || rec.SessionVersion != c.SessionVersion {
			return Session{}, false, nil
		}
		// A session through a linked login lasts only while the link does.
		if login != c.Subject || len(a.admins) > 0 {
			logins, err := a.users.ListLogins(r.Context(), c.Subject)
			if err != nil {
				return Session{}, false, fmt.Errorf("%w: %v", errSessionStore, err)
			}
			if login != c.Subject && !slices.ContainsFunc(logins, func(l store.Login) bool { return l.LoginID == login }) {
				return Session{}, false, nil
			}
			superAdmin = a.anySuperAdmin(c.Subject, logins)
		}
		s.CanLookup, s.CanManageUsers, s.CanReadAPI = rec.CanLookup, rec.CanManageUsers, rec.CanReadAPI
		if rec.Username != "" {
			s.Username, s.AvatarURL = rec.Username, rec.AvatarURL
		}
	} else if c.SessionVersion != 0 || a.isSuperAdmin(c.Subject) {
		// A version-N token for a row that no longer exists: removed.
		// Super-admins always have a row (see completeLogin), so a row-less
		// one holds a pre-row token that cannot be revoked.
		return Session{}, false, nil
	}
	if superAdmin {
		s.CanLookup, s.CanManageUsers, s.CanReadAPI, s.IsSuperAdmin = true, true, true, true
	}
	return s, true, nil
}

func (a *authService) exchangeCode(ctx context.Context, code, redirectURL string) (string, error) {
	v := url.Values{}
	v.Set("client_id", a.cfg.ClientID)
	v.Set("client_secret", a.cfg.ClientSecret)
	v.Set("grant_type", "authorization_code")
	v.Set("code", code)
	v.Set("redirect_uri", redirectURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.TokenURL, strings.NewReader(v.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("discord token exchange failed: %s", strings.TrimSpace(string(body)))
	}
	var p struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return "", err
	}
	if strings.TrimSpace(p.AccessToken) == "" {
		return "", errors.New("discord token exchange returned no access token")
	}
	return p.AccessToken, nil
}

func (a *authService) fetchUser(ctx context.Context, accessToken string) (discordProfile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.UserURL, nil)
	if err != nil {
		return discordProfile{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := a.client.Do(req)
	if err != nil {
		return discordProfile{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return discordProfile{}, fmt.Errorf("discord user fetch failed: %s", strings.TrimSpace(string(body)))
	}
	var d discordProfile
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return discordProfile{}, err
	}
	if !validSnowflake(d.ID) {
		return discordProfile{}, errors.New("discord user payload had no valid id")
	}
	return d, nil
}

// validSnowflake reports whether id is a 17-20 digit Discord snowflake.
func validSnowflake(id string) bool {
	if len(id) < 17 || len(id) > 20 {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// returnPath is the page to come back to after login: the path, plus
// "?kiosk" when a kiosk page (/, /map, /kills) was open in kiosk mode. Any
// other query is dropped, and other pages ignore a kiosk param.
func returnPath(u *url.URL) string {
	q := u.Query()
	kioskPage := u.Path == "/" || u.Path == "/map" || u.Path == "/kills"
	if kioskPage && q.Has("kiosk") && q.Get("kiosk") != "0" {
		return u.Path + "?kiosk"
	}
	return u.Path
}

// safeReturnPath reports whether p may be returned to after login: only the
// app's own pages (the kiosk pages also with exactly "?kiosk") and invite
// links, never another site or an API route.
func safeReturnPath(p string) bool {
	switch p {
	case "/", "/profile", "/admin", "/map", "/kills",
		"/?kiosk", "/map?kiosk", "/kills?kiosk":
		return true
	}
	token, ok := strings.CutPrefix(p, "/s/")
	if !ok || token == "" || len(token) > 128 {
		return false
	}
	for _, c := range token {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
