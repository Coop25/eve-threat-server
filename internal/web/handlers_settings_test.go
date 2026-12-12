package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSettingsDefaultsAndRoundTrip(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	c.login(adminID)

	var got settingsJSON
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/me/settings", "")), &got); err != nil {
		t.Fatal(err)
	}
	want := settingsJSON{Window: "90d", SpaceFilter: "all", IncludeStructures: true, IncludeDeployables: true,
		IncludePadding: true, HighThreatKills: 3, HighThreatGanks: 1}
	if got != want {
		t.Fatalf("defaults = %+v, want %+v", got, want)
	}

	put := `{"window":"1y","space_filter":"lowsec","include_structures":false,"include_deployables":true,` +
		`"include_padding":false,"high_threat_kills":5,"high_threat_ganks":2,"nearby_jumps":3,"alert_sound":true}`
	c.mustStatus(200, "PUT", "/api/me/settings", put)
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/me/settings", "")), &got); err != nil {
		t.Fatal(err)
	}
	want = settingsJSON{Window: "1y", SpaceFilter: "lowsec", IncludeDeployables: true,
		HighThreatKills: 5, HighThreatGanks: 2, NearbyJumps: 3, AlertSound: true}
	if got != want {
		t.Fatalf("round trip = %+v, want %+v", got, want)
	}
	stored, err := e.st.GetSettings(t.Context(), adminID)
	if err != nil || stored.Window.Hours() != 365*24 {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
}

func TestSettingsInvalidIs400(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	c.login(adminID)
	ok := map[string]string{"window": `"90d"`, "space_filter": `"all"`, "high_threat_kills": `3`, "high_threat_ganks": `1`, "nearby_jumps": `0`}
	build := func(over map[string]string) string {
		var parts []string
		for k, v := range ok {
			if o, has := over[k]; has {
				v = o
			}
			parts = append(parts, `"`+k+`":`+v)
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	for name, over := range map[string]map[string]string{
		"window":    {"window": `"2d"`},
		"no window": {"window": `""`},
		"space":     {"space_filter": `"deepspace"`},
		"kills":     {"high_threat_kills": `0`},
		"ganks":     {"high_threat_ganks": `-1`},
		"nearby":    {"nearby_jumps": `11`},
	} {
		if got, out := c.do("PUT", "/api/me/settings", build(over)); got != http.StatusBadRequest || !strings.Contains(out, "invalid settings") {
			t.Errorf("%s: PUT = %d %s, want 400 invalid settings", name, got, out)
		}
	}
	if got, _ := c.do("PUT", "/api/me/settings", `{"window":"90d","bogus":1}`); got != http.StatusBadRequest {
		t.Errorf("unknown field = %d, want 400", got)
	}
	// Nothing invalid was stored.
	var got settingsJSON
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/me/settings", "")), &got); err != nil || got.Window != "90d" {
		t.Fatalf("settings after bad PUTs = %+v, %v", got, err)
	}
}

func TestSettingsRequireLookup(t *testing.T) {
	e := newEnv(t)
	anon := e.newClient()
	if got, _ := anon.do("GET", "/api/me/settings", ""); got != http.StatusUnauthorized {
		t.Fatalf("anonymous GET = %d, want 401", got)
	}
	if got, _ := anon.do("PUT", "/api/me/settings", `{}`); got != http.StatusUnauthorized {
		t.Fatalf("anonymous PUT = %d, want 401", got)
	}
}

func TestIndexAndStaticAssets(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	resp, err := c.Get(e.app.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/auth/login" {
		t.Fatalf("signed-out / = %d -> %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	nolookup := e.newClient()
	nolookup.login(userID)
	resp, err = nolookup.Get(e.app.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/access-needed" {
		t.Fatalf("no-lookup / = %d -> %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	admin := e.newClient()
	admin.login(adminID)
	if out := admin.mustStatus(200, "GET", "/", ""); !strings.Contains(out, "index") {
		t.Fatalf("/ = %q", out)
	}
	for path, want := range map[string]string{"/static/app.js": "text/javascript", "/static/styles.css": "text/css"} {
		resp, err := c.Get(e.app.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), want) {
			t.Errorf("%s = %d %q", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	// HTML pages are only served by their guarded routes.
	for _, path := range []string{"/static/index.html", "/static/access-needed.html", "/static/missing.js"} {
		if got, _ := c.do("GET", path, ""); got != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", path, got)
		}
	}
}

func TestCurrentSessionNamesChannelOwner(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	if out := admin.mustStatus(200, "GET", "/api/sessions/current", ""); strings.Contains(out, "owner_name") || strings.Contains(out, "share_url") {
		t.Fatalf("personal session has owner_name: %s", out)
	}
	_, token := admin.share()
	guest := e.signedIn(admin, userID)
	if got, _ := guest.openLink(token); got != http.StatusFound {
		t.Fatalf("join = %d", got)
	}
	var v struct {
		Shared      bool   `json:"shared"`
		IsOwner     bool   `json:"is_owner"`
		OwnerName   string `json:"owner_name"`
		MemberCount int    `json:"member_count"`
		Members     []any  `json:"members"`
		ShareURL    string `json:"share_url"`
	}
	if err := json.Unmarshal([]byte(guest.mustStatus(200, "GET", "/api/sessions/current", "")), &v); err != nil {
		t.Fatal(err)
	}
	if !v.Shared || v.IsOwner || v.OwnerName == "" || v.MemberCount != 2 || len(v.Members) != 0 {
		t.Fatalf("guest view = %+v", v)
	}
	if !strings.HasSuffix(v.ShareURL, "/s/"+token) {
		t.Fatalf("guest share_url = %q, want suffix /s/%s", v.ShareURL, token)
	}
	var ov struct {
		ShareURL string `json:"share_url"`
	}
	if err := json.Unmarshal([]byte(admin.mustStatus(200, "GET", "/api/sessions/current", "")), &ov); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(ov.ShareURL, "/s/"+token) {
		t.Fatalf("owner share_url = %q, want suffix /s/%s", ov.ShareURL, token)
	}
}
