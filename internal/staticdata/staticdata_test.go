package staticdata

import (
	"archive/tar"
	"bytes"
	"context"
	"flag"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
	"github.com/ulikunitz/xz"
)

var update = flag.Bool("update", false, "regenerate testdata/reference-mini.tar.xz")

const fixturePath = "testdata/reference-mini.tar.xz"

// TestWriteFixture regenerates the fixture when run with -update.
func TestWriteFixture(t *testing.T) {
	if !*update {
		t.Skip("run with -update to regenerate the fixture")
	}
	files := []struct{ name, body string }{
		{"reference-data/meta.json", `{"build_time":"2026-12-11T00:00:00Z","sde":{"version":3001}}`},
		{"reference-data/solar_systems.json", `{
"30000001":{"solar_system_id":30000001,"name":{"en":"Alpha"},"security_status":0.8583,"constellation_id":20000001,"region_id":10000001,"stargates_to_system_ids":[30000002]},
"30000002":{"solar_system_id":30000002,"name":{"en":"Beta"},"security_status":0.4,"constellation_id":20000001,"region_id":10000001,"stargates_to_system_ids":[30000001,30000003]},
"30000003":{"solar_system_id":30000003,"name":{"en":"Gamma"},"security_status":0.1,"constellation_id":20000001,"region_id":10000001,"stargates_to_system_ids":[30000002,30000004]},
"30000004":{"solar_system_id":30000004,"name":{"en":"Delta"},"security_status":-0.3,"constellation_id":20000002,"region_id":10000001,"stargates_to_system_ids":[30000003]}}`},
		{"reference-data/categories.json", `{"6":{"category_id":6,"name":{"en":"Ship"}},"65":{"category_id":65,"name":{"en":"Structure"}}}`},
		{"reference-data/groups.json", `{
"463":{"group_id":463,"category_id":6,"name":{"en":"Mining Barge"}},
"834":{"group_id":834,"category_id":6,"name":{"en":"Stealth Bomber"}},
"1657":{"group_id":1657,"category_id":65,"name":{"en":"Citadel"}}}`},
		{"reference-data/types.json", `{
"17480":{"type_id":17480,"group_id":463,"name":{"en":"Procurer"}},
"11377":{"type_id":11377,"group_id":834,"name":{"en":"Nemesis"}},
"35832":{"type_id":35832,"group_id":1657,"name":{"en":"Astrahus"}},
"99999":{"type_id":99999,"group_id":4242,"name":{"en":"Orphan"}}}`},
	}
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	xw, err := xz.NewWriter(&out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := xw.Write(tarBuf.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixturePath, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixtureServer(t *testing.T) *httptest.Server {
	t.Helper()
	data, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func loadedSnapshot(t *testing.T) (*store.Store, *Snapshot) {
	t.Helper()
	st := store.NewTestStore(t)
	srv := fixtureServer(t)
	ctx := context.Background()
	if err := Load(ctx, srv.Client(), srv.URL, st); err != nil {
		t.Fatal(err)
	}
	snap, err := NewSnapshot(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	return st, snap
}

func TestLoadFixture(t *testing.T) {
	_, snap := loadedSnapshot(t)
	sec, ok := snap.SystemSecurity(30000001)
	if !ok || math.Abs(sec-0.858) > 0.001 {
		t.Fatalf("security = %v, %v", sec, ok)
	}
	if g, ok := snap.ShipGroup(17480); !ok || g != 463 {
		t.Fatalf("ShipGroup = %d, %v", g, ok)
	}
	if c, ok := snap.ShipCategory(35832); !ok || c != StructureCategory {
		t.Fatalf("ShipCategory = %d, %v", c, ok)
	}
	if _, ok := snap.ShipGroup(99999); ok {
		t.Fatal("type with unknown group should be skipped")
	}
	if snap.SystemName(30000002) != "Beta" {
		t.Fatalf("name = %q", snap.SystemName(30000002))
	}
	if id, ok := snap.SystemByName("gAmMa"); !ok || id != 30000003 {
		t.Fatalf("SystemByName = %d, %v", id, ok)
	}
	if _, ok := snap.SystemByName("nowhere"); ok {
		t.Fatal("unexpected match")
	}
}

func TestLoadSkipsSameBuild(t *testing.T) {
	st, _ := loadedSnapshot(t)
	ctx := context.Background()
	if _, err := st.Pool().Exec(ctx, `UPDATE systems SET name='Edited' WHERE system_id=30000001`); err != nil {
		t.Fatal(err)
	}
	srv := fixtureServer(t)
	if err := Load(ctx, srv.Client(), srv.URL, st); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := st.Pool().QueryRow(ctx, `SELECT name FROM systems WHERE system_id=30000001`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Edited" {
		t.Fatalf("second load rewrote tables, name = %q", name)
	}
	// A different stored build is replaced.
	if _, err := st.Pool().Exec(ctx, `UPDATE static_meta SET value='older'`); err != nil {
		t.Fatal(err)
	}
	if err := Load(ctx, srv.Client(), srv.URL, st); err != nil {
		t.Fatal(err)
	}
	if err := st.Pool().QueryRow(ctx, `SELECT name FROM systems WHERE system_id=30000001`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Alpha" {
		t.Fatalf("new build not loaded, name = %q", name)
	}
}

func TestLoadRejectsBadStatus(t *testing.T) {
	st := store.NewTestStore(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if err := Load(context.Background(), srv.Client(), srv.URL, st); err == nil {
		t.Fatal("expected error")
	}
}

func TestJumpsWithin(t *testing.T) {
	_, snap := loadedSnapshot(t)
	got := snap.JumpsWithin(30000001, 2)
	want := map[int32]int{30000001: 0, 30000002: 1, 30000003: 2}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestSecurityClass(t *testing.T) {
	cases := []struct {
		sec  float64
		id   int32
		want threat.Space
	}{
		{0.45, 30000001, threat.Highsec},
		{0.44, 30000001, threat.Lowsec},
		{0.05, 30000001, threat.Lowsec},
		{0.04, 30000001, threat.Nullsec},
		{-0.3, 30000001, threat.Nullsec},
		{0, 31000001, threat.Wormhole},
	}
	for _, c := range cases {
		if got := SecurityClass(c.sec, c.id); got != c.want {
			t.Errorf("SecurityClass(%v, %d) = %v, want %v", c.sec, c.id, got, c.want)
		}
	}
}

func TestClassMembership(t *testing.T) {
	if !IsPvETarget(463) || !IsHunterHull(834) || !IsGankHull(16240, 420) || !IsGankHull(0, 1201) {
		t.Fatal("expected membership")
	}
	if IsHunterHull(27) || IsGankHull(587, 25) {
		t.Fatal("unexpected membership")
	}
	if !IsPaddingVictim(31) || IsPaddingVictim(463) {
		t.Fatal("padding victim wrong")
	}
}
