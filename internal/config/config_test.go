package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const secret32 = "0123456789abcdef0123456789abcdef"

func TestLoadDefaults(t *testing.T) {
	t.Setenv("ETS_DATABASE_URL", "postgres://x")
	t.Setenv("ETS_SESSION_SECRET", secret32)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":8080" {
		t.Errorf("Addr = %q", cfg.Addr)
	}
	if cfg.R2Z2RPS != 4 {
		t.Errorf("R2Z2RPS = %v", cfg.R2Z2RPS)
	}
	if cfg.BackfillDays != 365 || cfg.RetentionDays != 365 {
		t.Errorf("days = %d/%d", cfg.BackfillDays, cfg.RetentionDays)
	}
	if cfg.CardTTL != 15*time.Minute {
		t.Errorf("CardTTL = %v", cfg.CardTTL)
	}
	if cfg.ScanMaxLines != 5000 || cfg.ScanMaxBytes != 256<<10 {
		t.Errorf("scan limits = %d lines / %d bytes", cfg.ScanMaxLines, cfg.ScanMaxBytes)
	}
	if cfg.ZkillAPIInterval != 2*time.Second {
		t.Errorf("ZkillAPIInterval = %v", cfg.ZkillAPIInterval)
	}
	if !cfg.IngestLive || !cfg.IngestBackfill || !cfg.Enrichment {
		t.Errorf("ingest switches should default on: %+v", cfg)
	}
	if !strings.Contains(cfg.StaticDataURL, "reference-data-latest.tar.xz") {
		t.Errorf("StaticDataURL = %q", cfg.StaticDataURL)
	}
}

func TestLoadSuperAdmins(t *testing.T) {
	t.Setenv("ETS_DATABASE_URL", "postgres://x")
	t.Setenv("ETS_SESSION_SECRET", secret32)
	t.Setenv("ETS_SUPER_ADMIN_USER_IDS", "1,2")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SuperAdminUserIDs) != 2 || cfg.SuperAdminUserIDs[1] != "2" {
		t.Errorf("SuperAdminUserIDs = %v", cfg.SuperAdminUserIDs)
	}
}

func TestLoadRequiresDatabaseURL(t *testing.T) {
	t.Setenv("ETS_DATABASE_URL", "")
	t.Setenv("ETS_SESSION_SECRET", secret32)
	if _, err := Load(); err == nil {
		t.Fatal("expected error without ETS_DATABASE_URL")
	}
}

func TestLoadRejectsShortSecret(t *testing.T) {
	t.Setenv("ETS_DATABASE_URL", "postgres://x")
	t.Setenv("ETS_SESSION_SECRET", "too-short")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for short session secret")
	}
}

func TestLoadRejectsNonPositiveNumbers(t *testing.T) {
	for _, v := range []struct{ name, value string }{
		{"ETS_R2Z2_RPS", "0"},
		{"ETS_ZKILL_API_INTERVAL", "0s"},
		{"ETS_BACKFILL_DAYS", "0"},
		{"ETS_RETENTION_DAYS", "-1"},
		{"ETS_CARD_TTL", "0s"},
		{"ETS_SCAN_MAX_LINES", "0"},
		{"ETS_SCAN_MAX_BYTES", "-1"},
	} {
		t.Run(v.name, func(t *testing.T) {
			t.Setenv("ETS_DATABASE_URL", "postgres://x")
			t.Setenv("ETS_SESSION_SECRET", secret32)
			t.Setenv(v.name, v.value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), v.name) {
				t.Fatalf("Load with %s=%s: err = %v, want one naming it", v.name, v.value, err)
			}
		})
	}
}

func TestLoadRejectsR2Z2RateAtOrAboveLimit(t *testing.T) {
	for _, v := range []string{"15", "20"} {
		t.Setenv("ETS_DATABASE_URL", "postgres://x")
		t.Setenv("ETS_SESSION_SECRET", secret32)
		t.Setenv("ETS_R2Z2_RPS", v)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ETS_R2Z2_RPS") {
			t.Fatalf("ETS_R2Z2_RPS=%s: err = %v, want rejection", v, err)
		}
	}
	t.Setenv("ETS_R2Z2_RPS", "14.5")
	if _, err := Load(); err != nil {
		t.Fatalf("ETS_R2Z2_RPS=14.5: %v", err)
	}
}

func TestLoadRejectsEmptyAddr(t *testing.T) {
	t.Setenv("ETS_DATABASE_URL", "postgres://x")
	t.Setenv("ETS_SESSION_SECRET", secret32)
	t.Setenv("ETS_ADDR", "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ETS_ADDR") {
		t.Fatalf("empty ETS_ADDR: err = %v, want rejection", err)
	}
}

func TestLoadTrustedProxiesDefault(t *testing.T) {
	t.Setenv("ETS_DATABASE_URL", "postgres://x")
	t.Setenv("ETS_SESSION_SECRET", secret32)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"127.0.0.0/8", "::1/128", "cloudflared"}
	if strings.Join(cfg.TrustedProxies, ",") != strings.Join(want, ",") {
		t.Errorf("TrustedProxies = %q, want %q", cfg.TrustedProxies, want)
	}
	if cfg.ClientIPHeader != "" {
		t.Errorf("ClientIPHeader = %q, want blank (CF-Connecting-IP)", cfg.ClientIPHeader)
	}
}

func TestLoadRejectsInvalidTrustedProxy(t *testing.T) {
	t.Setenv("ETS_DATABASE_URL", "postgres://x")
	t.Setenv("ETS_SESSION_SECRET", secret32)
	t.Setenv("ETS_TRUSTED_PROXIES", "10.0.0.0/8,10.0.0.300")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "ETS_TRUSTED_PROXIES") || !strings.Contains(err.Error(), "10.0.0.300") {
		t.Fatalf("err = %v, want an ETS_TRUSTED_PROXIES error naming the entry", err)
	}
}

func TestLoadMetricsAddr(t *testing.T) {
	t.Setenv("ETS_DATABASE_URL", "postgres://x")
	t.Setenv("ETS_SESSION_SECRET", secret32)
	cfg, err := Load()
	if err != nil || cfg.MetricsAddr != "" {
		t.Fatalf("default: %q %v", cfg.MetricsAddr, err)
	}
	t.Setenv("ETS_METRICS_ADDR", ":9090")
	if cfg, err = Load(); err != nil || cfg.MetricsAddr != ":9090" {
		t.Fatalf("set: %q %v", cfg.MetricsAddr, err)
	}
}

func TestLoadAlertSettings(t *testing.T) {
	t.Setenv("ETS_DATABASE_URL", "postgres://x")
	t.Setenv("ETS_SESSION_SECRET", secret32)
	cfg, err := Load()
	if err != nil || cfg.AlertWebhookURL != "" || cfg.AlertStall != 15*time.Minute {
		t.Fatalf("defaults: %+v %v", cfg, err)
	}
	t.Setenv("ETS_ALERT_WEBHOOK_URL", "https://discord.com/api/webhooks/1/abc")
	if cfg, err = Load(); err != nil || cfg.AlertWebhookURL == "" {
		t.Fatalf("https: %v", err)
	}
	t.Setenv("ETS_ALERT_WEBHOOK_URL", "http://discord.com/api/webhooks/1/abc")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "ETS_ALERT_WEBHOOK_URL") || strings.Contains(err.Error(), "abc") {
		t.Fatalf("http must be rejected without echoing the URL: %v", err)
	}
	t.Setenv("ETS_ALERT_WEBHOOK_URL", "")
	t.Setenv("ETS_ALERT_STALL", "0s")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "ETS_ALERT_STALL") {
		t.Fatalf("zero stall: %v", err)
	}
}

func TestLoadAffiliationRefresh(t *testing.T) {
	t.Setenv("ETS_DATABASE_URL", "postgres://x")
	t.Setenv("ETS_SESSION_SECRET", secret32)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !c.AffiliationRefresh || c.AffiliationBatch != 1000 || c.AffiliationWaitMin != 5*time.Minute || c.AffiliationWaitMax != 20*time.Minute ||
		c.AffiliationRefreshAfter != 6*time.Hour {
		t.Fatalf("defaults: %v %d %v %v", c.AffiliationRefresh, c.AffiliationBatch, c.AffiliationWaitMin, c.AffiliationWaitMax)
	}
	for _, bad := range []map[string]string{
		{"ETS_AFFILIATION_BATCH": "0"},
		{"ETS_AFFILIATION_BATCH": "1001"},
		{"ETS_AFFILIATION_WAIT_MIN": "30s"},
		{"ETS_AFFILIATION_WAIT_MIN": "10m", "ETS_AFFILIATION_WAIT_MAX": "5m"},
		{"ETS_AFFILIATION_REFRESH_AFTER": "30m"},
		{"ETS_AFFILIATION_REFRESH_AFTER": "25h"},
	} {
		t.Run(fmt.Sprint(bad), func(t *testing.T) {
			for k, v := range bad {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatalf("%v accepted", bad)
			}
		})
	}
}
