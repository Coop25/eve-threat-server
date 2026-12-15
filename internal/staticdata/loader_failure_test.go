package staticdata

import (
	"archive/tar"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/ulikunitz/xz"
)

type tarFile struct{ name, body string }

func buildArchive(t *testing.T, files []tarFile) []byte {
	t.Helper()
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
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
	if _, err := xw.Write(tb.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

const (
	okMeta    = `{"build_time":"2026-12-11T00:00:00Z","sde":{"version":7}}`
	okSystems = `{"1":{"solar_system_id":1,"name":{"en":"A"},"security_status":0.9,"stargates_to_system_ids":[2]},
"2":{"solar_system_id":2,"name":{"en":"B"},"security_status":0.1,"stargates_to_system_ids":[1]}}`
	okGroups = `{"10":{"group_id":10,"category_id":6}}`
	okTypes  = `{"100":{"type_id":100,"group_id":10,"name":{"en":"Ship"}}}`
)

func okFiles() map[string]string {
	return map[string]string{"meta.json": okMeta, "solar_systems.json": okSystems, "groups.json": okGroups, "types.json": okTypes}
}

// load serves the given files (in a fixed order, meta first unless metaLast)
// and returns Load's error plus the store.
func loadFiles(t *testing.T, files map[string]string, metaLast bool) (*store.Store, error) {
	t.Helper()
	var list []tarFile
	if !metaLast {
		if m, ok := files["meta.json"]; ok {
			list = append(list, tarFile{"meta.json", m})
		}
	}
	for _, n := range []string{"solar_systems.json", "regions.json", "groups.json", "types.json"} {
		if b, ok := files[n]; ok {
			list = append(list, tarFile{n, b})
		}
	}
	if metaLast {
		list = append(list, tarFile{"meta.json", files["meta.json"]})
	}
	return loadArchive(t, buildArchive(t, list))
}

func loadArchive(t *testing.T, data []byte) (*store.Store, error) {
	t.Helper()
	st := store.NewTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(data) }))
	t.Cleanup(srv.Close)
	return st, Load(context.Background(), srv.Client(), srv.URL, st)
}

func mustFail(t *testing.T, files map[string]string, want string) {
	t.Helper()
	st, err := loadFiles(t, files, false)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want containing %q", err, want)
	}
	if b, _ := st.StaticBuild(context.Background()); b != "" {
		t.Fatalf("failed load recorded build %q", b)
	}
}

func without(name string) map[string]string {
	f := okFiles()
	delete(f, name)
	return f
}

func with(name, body string) map[string]string {
	f := okFiles()
	f[name] = body
	return f
}

func TestLoadRejectsMissingFile(t *testing.T) {
	for _, n := range []string{"meta.json", "solar_systems.json", "groups.json", "types.json"} {
		t.Run(n, func(t *testing.T) {
			mustFail(t, without(n), "missing")
		})
	}
}

func TestLoadRejectsEmptyData(t *testing.T) {
	mustFail(t, with("solar_systems.json", `{}`), "no systems")
	mustFail(t, with("groups.json", `{}`), "no systems, types or groups")
	mustFail(t, with("types.json", `{}`), "no systems, types or groups")
}

func TestLoadRejectsGroupMismatch(t *testing.T) {
	// Every type points at a group that groups.json does not have.
	mustFail(t, with("groups.json", `{"99":{"group_id":99,"category_id":6}}`), "have no group or name")
}

func TestLoadRejectsMostlyOrphanTypes(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"100":{"type_id":100,"group_id":10,"name":{"en":"Ship"}}`)
	for i := 101; i < 120; i++ {
		sb.WriteString(`,"` + itoa(i) + `":{"type_id":` + itoa(i) + `,"group_id":77,"name":{"en":"X"}}`)
	}
	sb.WriteString(`}`)
	mustFail(t, with("types.json", sb.String()), "have no group or name")
}

func itoa(i int) string { return strconv.Itoa(i) }

func TestLoadRejectsMissingSecurity(t *testing.T) {
	mustFail(t, with("solar_systems.json", `{"1":{"solar_system_id":1,"name":{"en":"A"},"stargates_to_system_ids":[2]}}`), "no security_status")
}

func TestLoadRejectsEmptySystemName(t *testing.T) {
	mustFail(t, with("solar_systems.json", `{"1":{"solar_system_id":1,"name":{},"security_status":0.5,"stargates_to_system_ids":[2]}}`), "no name.en")
}

func TestLoadRejectsNoStargates(t *testing.T) {
	mustFail(t, with("solar_systems.json", `{"1":{"solar_system_id":1,"name":{"en":"A"},"security_status":0.5}}`), "no stargate links")
}

func TestLoadRejectsDuplicateFile(t *testing.T) {
	data := buildArchive(t, []tarFile{{"meta.json", okMeta}, {"a/types.json", okTypes}, {"b/types.json", okTypes}})
	if _, err := loadArchive(t, data); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadMetaAfterData(t *testing.T) {
	st, err := loadFiles(t, okFiles(), true)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := st.StaticBuild(context.Background()); b != "7" {
		t.Fatalf("build = %q", b)
	}
}

func TestLoadArrayFormAndKeyIDs(t *testing.T) {
	f := okFiles()
	// Array form with explicit IDs for systems and groups.
	f["solar_systems.json"] = `[{"solar_system_id":1,"name":{"en":"A"},"security_status":0.9,"stargates_to_system_ids":[2]},
{"solar_system_id":2,"name":{"en":"B"},"security_status":0.1,"stargates_to_system_ids":[1]}]`
	f["groups.json"] = `[{"group_id":10,"category_id":6}]`
	// Object form with IDs only in the keys.
	f["types.json"] = `{"100":{"group_id":10,"name":{"en":"Ship"}}}`
	st, err := loadFiles(t, f, false)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := NewSnapshot(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if g, ok := snap.ShipGroup(100); !ok || g != 10 {
		t.Fatalf("ShipGroup = %d %v", g, ok)
	}
	if got := snap.JumpsWithin(1, 1); got[2] != 1 {
		t.Fatalf("jumps = %v", got)
	}
}

func TestLoadToleratesFewOrphanTypes(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"500":{"type_id":500,"group_id":77,"name":{"en":"Orphan"}}`)
	for i := 100; i < 110; i++ {
		sb.WriteString(`,"` + itoa(i) + `":{"type_id":` + itoa(i) + `,"group_id":10,"name":{"en":"X"}}`)
	}
	sb.WriteString(`}`)
	st, err := loadFiles(t, with("types.json", sb.String()), false)
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := NewSnapshot(context.Background(), st)
	if _, ok := snap.ShipGroup(500); ok {
		t.Fatal("orphan type should be skipped")
	}
}

func TestLoadReadsPositionsAndRegions(t *testing.T) {
	f := okFiles()
	f["solar_systems.json"] = `{"1":{"solar_system_id":1,"name":{"en":"A"},"security_status":0.9,"region_id":10000001,"position2_d":{"x":1.5,"y":-2},"stargates_to_system_ids":[2]},
"2":{"solar_system_id":2,"name":{"en":"B"},"security_status":0.1,"region_id":10000001,"stargates_to_system_ids":[1]}}`
	f["regions.json"] = `{"10000001":{"region_id":10000001,"name":{"en":"Derelik"},"description":{"en":"long text"}},
"10000002":{"region_id":10000002,"name":{}}}`
	st, err := loadFiles(t, f, false)
	if err != nil {
		t.Fatal(err)
	}
	systems, regions, _, err := st.MapData(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(systems) != 1 || systems[0].ID != 1 || systems[0].X != 1.5 || systems[0].Y != -2 || systems[0].RegionID != 10000001 {
		t.Fatalf("systems = %+v", systems)
	}
	if len(regions) != 1 || regions[0] != (store.StaticRegion{ID: 10000001, Name: "Derelik"}) {
		t.Fatalf("regions = %+v", regions)
	}
}

func TestLoadWithoutRegionsFile(t *testing.T) {
	st, err := loadFiles(t, okFiles(), false)
	if err != nil {
		t.Fatal(err)
	}
	_, regions, _, err := st.MapData(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(regions) != 0 {
		t.Fatalf("regions = %+v, want none", regions)
	}
}
