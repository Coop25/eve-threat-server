// Package config loads the application configuration from ETS_* environment
// variables.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/kelseyhightower/envconfig"

	"github.com/Coop25/eve-threat-server/internal/trustedproxy"
)

const (
	minSessionSecretBytes = 32
	// maxR2Z2RPS is zKillboard's per-IP R2Z2 limit; ETS_R2Z2_RPS must stay under it.
	maxR2Z2RPS = 15
)

// Config holds every setting read from the environment (prefix ETS_).
type Config struct {
	Addr      string `envconfig:"ADDR" default:":8080"`
	LocalAddr string `envconfig:"LOCAL_ADDR"`
	// MetricsAddr, when set, serves Prometheus metrics at /metrics on its
	// own listener (never the public or LAN one).
	MetricsAddr   string `envconfig:"METRICS_ADDR"`
	PublicBaseURL string `envconfig:"PUBLIC_BASE_URL"`
	DatabaseURL   string `envconfig:"DATABASE_URL" required:"true"`

	DiscordClientID     string `envconfig:"DISCORD_CLIENT_ID"`
	DiscordClientSecret string `envconfig:"DISCORD_CLIENT_SECRET"`
	DiscordRedirectURL  string `envconfig:"DISCORD_REDIRECT_URL"`

	EVEClientID     string `envconfig:"EVE_CLIENT_ID"`
	EVEClientSecret string `envconfig:"EVE_CLIENT_SECRET"`
	EVERedirectURL  string `envconfig:"EVE_REDIRECT_URL"`

	SessionSecret     string   `envconfig:"SESSION_SECRET" required:"true"`
	SuperAdminUserIDs []string `envconfig:"SUPER_ADMIN_USER_IDS"`
	CookieSecure      bool     `envconfig:"COOKIE_SECURE"`

	// TrustedProxies are CIDRs, IPs or hostnames (re-resolved every 30s) of
	// reverse proxies whose ClientIPHeader (blank means CF-Connecting-IP) is
	// believed for per-IP auth rate limits. The default trusts loopback and
	// the compose `cloudflared` service.
	TrustedProxies []string `envconfig:"TRUSTED_PROXIES" default:"127.0.0.0/8,::1/128,cloudflared"`
	ClientIPHeader string   `envconfig:"CLIENT_IP_HEADER"`

	R2Z2RPS          float64       `envconfig:"R2Z2_RPS" default:"4"`
	ZkillAPIInterval time.Duration `envconfig:"ZKILL_API_INTERVAL" default:"2s"`
	BackfillDays     int           `envconfig:"BACKFILL_DAYS" default:"365"`
	RetentionDays    int           `envconfig:"RETENTION_DAYS" default:"365"`
	CardTTL          time.Duration `envconfig:"CARD_TTL" default:"15m"`

	// ScanMaxLines and ScanMaxBytes cap one scan (Local member lines, bytes
	// of text). The defaults fit any local in the game.
	ScanMaxLines int `envconfig:"SCAN_MAX_LINES" default:"5000"`
	ScanMaxBytes int `envconfig:"SCAN_MAX_BYTES" default:"262144"`

	IngestLive     bool `envconfig:"INGEST_LIVE" default:"true"`
	IngestBackfill bool `envconfig:"INGEST_BACKFILL" default:"true"`
	Enrichment     bool `envconfig:"ENRICHMENT" default:"true"`

	// AffiliationRefresh keeps cached capsuleers' corporations and
	// alliances fresh in the background: every AffiliationWaitMin to
	// AffiliationWaitMax (random, never at startup) one ESI call checks up to
	// AffiliationBatch (at most 1000) of those last checked over
	// AffiliationRefreshAfter ago. Scans themselves refresh data over 24h old.
	AffiliationRefresh bool          `envconfig:"AFFILIATION_REFRESH" default:"true"`
	AffiliationBatch   int           `envconfig:"AFFILIATION_BATCH" default:"1000"`
	AffiliationWaitMin time.Duration `envconfig:"AFFILIATION_WAIT_MIN" default:"5m"`
	AffiliationWaitMax time.Duration `envconfig:"AFFILIATION_WAIT_MAX" default:"20m"`
	// AffiliationRefreshAfter is kept under 24h so the background refresh
	// gets to capsuleers before a scan would have to.
	AffiliationRefreshAfter time.Duration `envconfig:"AFFILIATION_REFRESH_AFTER" default:"6h"`

	// AlertWebhookURL, when set, is a Discord webhook (https) told about a
	// zKillboard ban, a live feed silent for AlertStall, and ingest gaps.
	AlertWebhookURL string        `envconfig:"ALERT_WEBHOOK_URL"`
	AlertStall      time.Duration `envconfig:"ALERT_STALL" default:"15m"`

	StaticDataURL string `envconfig:"STATIC_DATA_URL" default:"https://data.everef.net/reference-data/reference-data-latest.tar.xz"`
}

// Load reads and validates the configuration.
func Load() (Config, error) {
	var c Config
	if err := envconfig.Process("ETS", &c); err != nil {
		return Config{}, err
	}
	if c.Addr == "" {
		return Config{}, errors.New("ETS_ADDR must not be empty")
	}
	if c.DatabaseURL == "" {
		return Config{}, errors.New("ETS_DATABASE_URL is required")
	}
	if len(c.SessionSecret) < minSessionSecretBytes {
		return Config{}, fmt.Errorf("ETS_SESSION_SECRET must be at least %d bytes", minSessionSecretBytes)
	}
	for _, p := range []struct {
		name string
		ok   bool
	}{
		{"ETS_R2Z2_RPS", c.R2Z2RPS > 0},
		{"ETS_ZKILL_API_INTERVAL", c.ZkillAPIInterval > 0},
		{"ETS_BACKFILL_DAYS", c.BackfillDays > 0},
		{"ETS_RETENTION_DAYS", c.RetentionDays > 0},
		{"ETS_CARD_TTL", c.CardTTL > 0},
		{"ETS_SCAN_MAX_LINES", c.ScanMaxLines > 0},
		{"ETS_SCAN_MAX_BYTES", c.ScanMaxBytes > 0},
		{"ETS_ALERT_STALL", c.AlertStall > 0},
	} {
		if !p.ok {
			return Config{}, fmt.Errorf("%s must be greater than zero", p.name)
		}
	}
	if _, err := trustedproxy.Parse(c.TrustedProxies); err != nil {
		return Config{}, fmt.Errorf("ETS_TRUSTED_PROXIES: %w", err)
	}
	// The webhook URL is a secret: errors never echo it.
	if c.AlertWebhookURL != "" {
		if u, err := url.Parse(c.AlertWebhookURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return Config{}, errors.New("ETS_ALERT_WEBHOOK_URL must be an https:// URL")
		}
	}
	if c.AffiliationBatch < 1 || c.AffiliationBatch > 1000 {
		return Config{}, errors.New("ETS_AFFILIATION_BATCH must be from 1 to 1000 (ESI's limit for one call)")
	}
	if c.AffiliationWaitMin < time.Minute {
		return Config{}, errors.New("ETS_AFFILIATION_WAIT_MIN must be at least 1m")
	}
	if c.AffiliationWaitMax < c.AffiliationWaitMin {
		return Config{}, errors.New("ETS_AFFILIATION_WAIT_MAX must not be below ETS_AFFILIATION_WAIT_MIN")
	}
	if c.AffiliationRefreshAfter < time.Hour || c.AffiliationRefreshAfter > 24*time.Hour {
		return Config{}, errors.New("ETS_AFFILIATION_REFRESH_AFTER must be from 1h to 24h")
	}
	if c.R2Z2RPS >= maxR2Z2RPS {
		return Config{}, fmt.Errorf("ETS_R2Z2_RPS must be below %d (zKillboard's per-IP limit)", maxR2Z2RPS)
	}
	return c, nil
}
