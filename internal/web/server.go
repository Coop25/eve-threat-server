// Package web holds the HTTP routes.
package web

import (
	"context"
	"io/fs"
	"net/http"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killfeed"
	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/live"
	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

// Pinger reports database health.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Deps are the server's collaborators.
type Deps struct {
	DB Pinger
	// Users enables login, sessions and the admin user API when set.
	Users UserStore
	Auth  AuthConfig
	// Static serves page templates such as access-needed.html.
	Static fs.FS
	// OnUserRemoved runs after RemoveUser commits, for non-database cleanup
	// such as closing the user's live streams.
	OnUserRemoved func(userID string)
	// OnUserAccessChanged runs after a user's permissions change (their
	// sessions are revoked), e.g. to close their live streams.
	OnUserAccessChanged func(userID string)

	// Sessions and Hub enable the scan, session and stream routes (with Users).
	Sessions SessionStore
	Hub      *live.Hub
	// Tokens enables desktop tokens and POST /api/v1/scans (with Sessions and Hub).
	Tokens TokenStore
	// Activity enables POST /api/v1/systems/activity (with Tokens).
	Activity ActivityStore
	// Systems returns the current static data snapshot.
	Systems func() SystemIndex
	// Breakdowns enables GET /api/capsuleers/{id}/breakdown (with the scan routes).
	Breakdowns BreakdownSource
	// PublicBaseURL prefixes share links, e.g. https://threat.example.
	PublicBaseURL string
	// CardTTL is how long a channel card lives after its scan (default 15m).
	CardTTL time.Duration
	// Health, Enricher and ZKill feed the admin data health panel; Enricher
	// and ZKill may be nil.
	Health   HealthSource
	Enricher QueueLener
	ZKill    BanReporter
	// Affiliations is the background affiliation refresh; nil when it is off.
	Affiliations AffiliationReporter
	// FeedNames reports the kill feed's ESI name lookups; nil hides them.
	FeedNames FeedNameReporter
	// ESI reports the ESI client's requests and error budget; nil hides them.
	ESI ESIReporter
	// LabelQuality is the label measurement cards use, so the admin
	// "cards warn" flag matches them; nil falls back to the admin's own.
	LabelQuality func() scan.LabelQuality
	// ScanLimits caps one scan (lines and bytes); zero fields take
	// scan.DefaultLimits.
	ScanLimits scan.Limits
	// Standings enables the blue and watch list routes (with the scan
	// routes); Lookup resolves names for them and may be nil.
	Standings StandingsStore
	Lookup    EntityLookup
	// FindEntities finds the corporations and alliances called exactly a
	// name on ESI, for the map's History filter; nil searches the cache only.
	FindEntities func(ctx context.Context, name string) ([]store.EntityMatch, error)
	// Names checks an entry added by ID (from a card) against the name this
	// server stored for it; nil keeps the name the client sent.
	Names NameSource
	// Lists returns a user's blue and watch lists for scoring their stream;
	// nil means streams are scored without lists.
	Lists func(ctx context.Context, userID string) (*threat.Lists, error)
	// KillFeed streams live kills to map pages; Map serves map data and
	// KillNamer names stored kills for it. Nil when the map is not wired (e.g. minimal or test setups).
	KillFeed  *killfeed.Feed
	Map       MapStore
	KillNamer killfeed.Namer
	// Kills serves the kill feed page's daily stats; the page needs the map
	// stream too, so it is only routed when the map is.
	Kills KillsStore
	// StreamPing is how often an open map stream pings and re-checks its
	// caller's access; zero means pingInterval.
	StreamPing time.Duration
	// Now defaults to time.Now.
	Now func() time.Time
}

// MapStore is the slice of the store the galaxy map routes need.
type MapStore interface {
	MapData(ctx context.Context) ([]store.MapSystem, []store.StaticRegion, [][2]int32, error)
	MapHeat(ctx context.Context, since time.Time) ([]store.SystemHeat, error)
	MapRecent(ctx context.Context, since time.Time) ([]store.RecentKill, error)
	SystemKills(ctx context.Context, systemID int32, since, until time.Time, f store.KillFilter, limit int) ([]killmail.Killmail, error)
	MapHistory(ctx context.Context, from, until time.Time, hourly bool, f store.KillFilter) ([]store.HistoryBucket, error)
	SearchEntities(ctx context.Context, q string, limit int) ([]store.EntityMatch, error)
	StaticBuild(ctx context.Context) (string, error)
}

// KillsStore is the slice of the store the kill feed routes need. systems
// narrows each to those systems; nil means all.
type KillsStore interface {
	KillDayStats(ctx context.Context, dayStart time.Time, topGroups int, systems []int32) (store.KillDayStats, error)
	FeedKills(ctx context.Context, since time.Time, limit int, systems []int32) ([]killmail.Killmail, error)
	BiggestKill(ctx context.Context, dayStart time.Time, systems []int32) (*killmail.Killmail, error)
	FeedRecent(ctx context.Context, since time.Time, systems []int32) ([]store.FeedRecentKill, error)
}

// NameSource is the server's stored names by kind and ID; *store.Store
// satisfies it.
type NameSource interface {
	KnownName(ctx context.Context, kind string, id int64) (name string, ok bool, err error)
}

// SessionStore is the slice of the store the session, scan and stream
// routes need.
type SessionStore interface {
	CurrentSession(ctx context.Context, userID string) (store.Session, error)
	ShareFromPersonal(ctx context.Context, userID string, since time.Time) (store.Session, error)
	JoinByToken(ctx context.Context, userID, token string) (store.Session, error)
	Leave(ctx context.Context, userID string) error
	EndChannel(ctx context.Context, sessionID string) ([]string, error)
	OpenChannels(ctx context.Context) ([]store.Session, error)
	ChannelMembers(ctx context.Context, sessionID string) ([]string, error)
	ChannelsOwnedBy(ctx context.Context, userID string) ([]store.Session, error)
	AddScan(ctx context.Context, sc store.Scan) (store.Scan, error)
	LatestScansBySystem(ctx context.Context, sessionID string, since time.Time) ([]store.Scan, error)
	RemoveSystemScans(ctx context.Context, sessionID string, systemID int32) (int64, error)
	GetSettings(ctx context.Context, userID string) (store.UserSettings, error)
	SaveSettings(ctx context.Context, userID string, u store.UserSettings) error
}

// SystemIndex looks systems up; *staticdata.Snapshot satisfies it.
type SystemIndex interface {
	SystemByName(name string) (int32, bool)
	SystemName(id int32) string
	SearchSystems(q string, limit int) []staticdata.SystemMatch
	SystemSecurity(id int32) (float64, bool)
	JumpsWithin(from int32, max int) map[int32]int
}

const defaultCardTTL = 15 * time.Minute

// Server is the HTTP handler.
type Server struct {
	deps       Deps
	mux        *http.ServeMux
	auth       *authService
	limiter    *rateLimiter
	tokenLimit *tokenLimiter
	handler    http.Handler
	labels     labelCache
	history    *historyCache

	// activityLimit holds the kill activity rate buckets, per token. Scans
	// share nothing with it.
	activityLimit   *tokenLimiter
	activityGate    *activityGate
	activityTimeout time.Duration // shorter in tests
}

// NewServer builds the router.
func NewServer(deps Deps) *Server {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.CardTTL <= 0 {
		deps.CardTTL = defaultCardTTL
	}
	if deps.ScanLimits.MaxLines <= 0 {
		deps.ScanLimits.MaxLines = scan.DefaultLimits.MaxLines
	}
	if deps.ScanLimits.MaxBytes <= 0 {
		deps.ScanLimits.MaxBytes = scan.DefaultLimits.MaxBytes
	}
	// tokenLimit holds the scan rate buckets: per desktop token and per
	// user for the paste box (keys "user:<id>").
	s := &Server{deps: deps, mux: http.NewServeMux(), tokenLimit: newTokenLimiter(desktopRate, desktopBurst), history: newHistoryCache(),
		activityLimit: newTokenLimiter(activityRate, activityBurst), activityGate: newActivityGate(), activityTimeout: activityTimeLimit}
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	if deps.Users != nil {
		s.auth = newAuthService(deps.Auth, deps.Users)
		s.limiter = newRateLimiter()
		s.routeAuth()
		if deps.Sessions != nil && deps.Hub != nil && deps.Systems != nil {
			s.routeLive()
		}
	}
	// Refuses cross-site state-changing requests (Origin / Sec-Fetch-Site).
	// The desktop endpoint is bearer-authenticated (no cookies, so no CSRF
	// risk) and called by a native app that may send any Origin.
	cop := http.NewCrossOriginProtection()
	cop.AddInsecureBypassPattern("POST /api/v1/scans")
	s.handler = cop.Handler(s.mux)
	return s
}

func (s *Server) routeAuth() {
	s.mux.Handle("GET /auth/login", s.rateLimitByIP(s.handleLogin))
	s.mux.Handle("GET /auth/discord", s.rateLimitByIP(s.handleDiscordLogin))
	s.mux.Handle("GET /auth/callback", s.rateLimitByIP(s.handleCallback))
	s.mux.Handle("GET /auth/eve", s.rateLimitByIP(s.handleEVELogin))
	s.mux.Handle("GET /auth/eve/callback", s.rateLimitByIP(s.handleEVECallback))
	s.mux.Handle("POST /auth/link/{provider}", s.rateLimitByIP(s.handleLinkStart))
	s.mux.Handle("DELETE /api/me/logins/{id}", s.requireSession(http.HandlerFunc(s.handleUnlinkMine)))
	s.mux.HandleFunc("POST /auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /access-needed", s.handleAccessNeeded)
	s.mux.Handle("GET /api/me", s.requireSession(http.HandlerFunc(s.handleMe)))

	admin := func(h http.HandlerFunc) http.Handler {
		return s.requireAPI(PermManageUsers, h)
	}
	s.mux.Handle("GET /api/admin/users", admin(s.handleListUsers))
	s.mux.Handle("POST /api/admin/users", admin(s.handleAddUser))
	s.mux.Handle("PATCH /api/admin/users/{id}", admin(s.handleUpdateUser))
	s.mux.Handle("DELETE /api/admin/users/{id}", admin(s.handleRemoveUser))
	s.mux.Handle("DELETE /api/admin/users/{id}/logins/{login}", admin(s.handleAdminUnlink))
	s.mux.Handle("GET /api/admin/access-requests", admin(s.handleListAccessRequests))
	s.mux.Handle("DELETE /api/admin/access-requests/{id}", admin(s.handleDismissAccessRequest))
}

func (s *Server) routeLive() {
	lookup := func(h http.HandlerFunc) http.Handler { return s.requireAPI(PermLookup, h) }
	s.mux.Handle("GET /api/stream", s.withHubEpoch(lookup(s.handleStream)))
	s.mux.Handle("POST /api/scans", lookup(s.handlePostScan))
	s.mux.Handle("GET /api/systems", lookup(s.handleSystems))
	s.mux.Handle("GET /api/systems/near", lookup(s.handleSystemsNear))
	if s.deps.Breakdowns != nil {
		s.mux.Handle("GET /api/capsuleers/{id}/breakdown", lookup(s.handleBreakdown))
	}
	s.mux.Handle("GET /api/me/settings", lookup(s.handleGetSettings))
	s.mux.Handle("PUT /api/me/settings", lookup(s.handlePutSettings))
	s.mux.Handle("GET /api/sessions/current", lookup(s.handleCurrentSession))
	s.mux.Handle("POST /api/sessions/share", lookup(s.handleShare))
	s.mux.Handle("POST /api/sessions/leave", lookup(s.handleLeave))
	s.mux.Handle("DELETE /api/sessions/current/systems/{system_id}", lookup(s.handleRemoveSystem))
	// Owner (with lookup) or a user manager; checked in the handler.
	s.mux.Handle("POST /api/sessions/{id}/end", s.requireSession(http.HandlerFunc(s.handleEndChannel)))
	s.mux.Handle("GET /{$}", s.requirePage(http.HandlerFunc(s.handleIndex)))
	s.mux.HandleFunc("GET /static/{name}", s.handleStaticAsset)
	s.mux.Handle("GET /profile", s.requirePage(http.HandlerFunc(s.handleProfilePage)))
	s.mux.Handle("GET /admin", s.requirePage(http.HandlerFunc(s.handleAdminPage)))
	s.mux.Handle("GET /api/admin/channels", s.requireAPI(PermManageUsers, http.HandlerFunc(s.handleAdminChannels)))
	s.mux.Handle("POST /api/admin/channels/{id}/end", s.requireAPI(PermManageUsers, http.HandlerFunc(s.handleAdminEndChannel)))
	if s.deps.Health != nil {
		s.mux.Handle("GET /api/admin/health", s.requireAPI(PermManageUsers, http.HandlerFunc(s.handleAdminHealth)))
	}
	s.mux.Handle("GET /s/{token}", s.requirePage(http.HandlerFunc(s.handleJoinLink)))
	if s.deps.Tokens != nil {
		s.routeTokens(lookup)
	}
	if s.deps.Map != nil && s.deps.KillFeed != nil && s.deps.KillNamer != nil {
		s.mux.Handle("GET /map", s.requirePage(http.HandlerFunc(s.handleMapPage)))
		s.mux.Handle("GET /api/map/systems", lookup(s.handleMapSystems))
		s.mux.Handle("GET /api/map/heat", lookup(s.handleMapHeat))
		s.mux.Handle("GET /api/map/history", lookup(s.handleMapHistory))
		s.mux.Handle("GET /api/map/systems/{id}/kills", lookup(s.handleMapSystemKills))
		s.mux.Handle("GET /api/map/entities", lookup(s.handleMapEntities))
		s.mux.Handle("GET /api/map/stream", lookup(s.handleMapStream))
		if s.deps.Kills != nil {
			s.mux.Handle("GET /kills", s.requirePage(http.HandlerFunc(s.handleKillsPage)))
			s.mux.Handle("GET /api/kills/today", lookup(s.handleKillsToday))
		}
	}
	if s.deps.Standings != nil {
		s.mux.Handle("GET /api/standings", lookup(s.handleListStandings))
		s.mux.Handle("POST /api/standings", lookup(s.handlePutStanding))
		s.mux.Handle("DELETE /api/standings/{scope}/{kind}/{id}", lookup(s.handleRemoveStanding))
	}
}

func (s *Server) routeTokens(lookup func(http.HandlerFunc) http.Handler) {
	admin := func(h http.HandlerFunc) http.Handler { return s.requireAPI(PermManageUsers, h) }
	s.mux.Handle("GET /api/tokens", lookup(s.handleListTokens))
	s.mux.Handle("POST /api/tokens", lookup(s.handleCreateToken))
	s.mux.Handle("DELETE /api/tokens/{id}", lookup(s.handleRevokeToken))
	s.mux.Handle("GET /api/me/endpoint", lookup(s.handleEndpoint))
	s.mux.Handle("GET /api/admin/users/{id}/tokens", admin(s.handleAdminListTokens))
	s.mux.Handle("DELETE /api/admin/tokens/{id}", admin(s.handleAdminRevokeToken))
	s.mux.HandleFunc("POST /api/v1/scans", s.handleDesktopScan)
	if s.deps.Activity != nil {
		s.mux.HandleFunc("POST /api/v1/systems/activity", s.handleSystemActivity)
	}
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	if err := s.deps.DB.Ping(ctx); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"ok":false}` + "\n"))
		return
	}
	_, _ = w.Write([]byte(`{"ok":true}` + "\n"))
}
