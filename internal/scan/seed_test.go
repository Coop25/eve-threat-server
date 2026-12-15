package scan

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/esi"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
)

// Year-scale seed for the latency gate and the benchmark.
const (
	seedKills      = 300_000 // killmails over 365 days
	seedSystems    = 2_000   // extra systems the kills spread over
	seedBackground = 20_000  // attacking characters not in the scan
	seedScanned    = 100     // capsuleers in the scan
	seedMaxKills   = 500     // kills of the busiest scanned capsuleer
)

// seedYear loads a year of synthetic killmails into a fresh test store: 4
// attackers per kill from a background population, plus 100 scanned
// capsuleers ("Capsuleer 00".."Capsuleer 99", IDs 2000..2099) with a skewed
// spread of kills (capsuleer i has floor(500*(i/99)^3)). It returns the
// static snapshot to score with, the names and the resolver table.
func seedYear(tb testing.TB) (*store.Store, *staticdata.Snapshot, []string, map[string]store.Character) {
	tb.Helper()
	st := store.NewTestStore(tb)
	ctx := context.Background()

	systems := []store.StaticSystem{{ID: sysJita, Name: "Jita", Security: 0.9}, {ID: sysNeigh, Name: "Perimeter", Security: 0.9}}
	var links []store.StaticNeighbour
	links = append(links, store.StaticNeighbour{From: sysJita, To: sysNeigh}, store.StaticNeighbour{From: sysNeigh, To: sysJita})
	for i := int32(0); i < seedSystems; i++ {
		sec := []float64{0.9, 0.4, -0.3, -1}[i%4]
		id := 30100000 + i
		systems = append(systems, store.StaticSystem{ID: id, Name: fmt.Sprintf("S%04d", i), Security: sec})
		if i > 0 {
			links = append(links, store.StaticNeighbour{From: id, To: id - 1}, store.StaticNeighbour{From: id - 1, To: id})
		}
	}
	links = append(links, store.StaticNeighbour{From: sysNeigh, To: 30100000}, store.StaticNeighbour{From: 30100000, To: sysNeigh})
	if err := st.ReplaceStatic(ctx, "seed", systems, nil, links, []store.StaticType{
		{ID: 100, Name: "Hauler", GroupID: 28, CategoryID: 6}, {ID: 200, Name: "Stealth Bomber", GroupID: 834, CategoryID: 6},
		{ID: typeTornado, Name: "Tornado", GroupID: 1201, CategoryID: 6}, {ID: typeCapsule, Name: "Capsule", GroupID: 29, CategoryID: 6},
		{ID: typeVexor, Name: "Vexor Navy Issue", GroupID: 26, CategoryID: 6}, {ID: typeRifter, Name: "Rifter", GroupID: 25, CategoryID: 6},
		{ID: typeProcurer, Name: "Procurer", GroupID: 463, CategoryID: 6},
	}); err != nil {
		tb.Fatal(err)
	}
	snap, err := staticdata.NewSnapshot(ctx, st)
	if err != nil {
		tb.Fatal(err)
	}

	start := time.Now()
	// Bulk loading is far faster without the secondary indexes; they are
	// rebuilt afterwards from their own definitions, so the scan runs on
	// exactly the schema's indexes.
	var defs, idx []string
	rows, err := st.Pool().Query(ctx, `SELECT indexname, indexdef FROM pg_indexes
		WHERE schemaname = current_schema() AND tablename IN ('killmails', 'killmail_attackers') AND indexname NOT LIKE '%_pkey'`)
	if err != nil {
		tb.Fatal(err)
	}
	for rows.Next() {
		var n, d string
		if err := rows.Scan(&n, &d); err != nil {
			tb.Fatal(err)
		}
		idx, defs = append(idx, n), append(defs, d)
	}
	if rows.Err() != nil {
		tb.Fatal(rows.Err())
	}
	for _, n := range idx {
		if _, err := st.Pool().Exec(ctx, "DROP INDEX "+n); err != nil {
			tb.Fatal(err)
		}
	}
	for _, q := range []string{
		`SELECT setseed(0.42)`,
		fmt.Sprintf(`INSERT INTO killmails (killmail_id, hash, killmail_time, solar_system_id, victim_character_id,
			victim_corporation_id, victim_ship_type_id, attacker_count, labels, solo, labels_source)
		SELECT g, 'h', $1::timestamptz - make_interval(secs => random() * 365 * 86400),
			CASE WHEN g %% 50 = 0 THEN %d ELSE 30100000 + g %% %d END, 900000 + g %% 50000, 90,
			(ARRAY[100, %d, %d, %d, %d])[1 + g %% 5], 4,
			CASE WHEN g %% 7 = 0 THEN ARRAY['ganked'] ELSE '{}' END, false, 'live'
		FROM generate_series(1, %d) g`, sysJita, seedSystems, typeProcurer, typeVexor, typeRifter, typeCapsule, seedKills),
		fmt.Sprintf(`INSERT INTO killmail_attackers (killmail_id, killmail_time, character_id, corporation_id, alliance_id, ship_type_id, final_blow)
		SELECT k.killmail_id, k.killmail_time, 100000 + floor(random() * %d)::bigint, 6000 + floor(random() * 2000)::bigint,
			CASE WHEN random() < 0.5 THEN 0 ELSE 7000 + floor(random() * 300)::bigint END,
			(ARRAY[200, %d, %d])[1 + floor(random() * 3)::int], a = 1
		FROM killmails k CROSS JOIN generate_series(1, 4) a`, seedBackground, typeTornado, typeRifter),
		fmt.Sprintf(`INSERT INTO killmail_attackers (killmail_id, killmail_time, character_id, corporation_id, alliance_id, ship_type_id, final_blow)
		SELECT k.killmail_id, k.killmail_time, 2000 + c.i, %d + c.i %% 10, 9000 + c.i %% 3, 200, false
		FROM generate_series(0, %d) c(i)
		CROSS JOIN LATERAL generate_series(1, floor(%d * power(c.i / %d.0, 3))::int) j
		JOIN killmails k ON k.killmail_id = 1 + ((c.i * 7919 + j * 104729) %% %d)`,
			hunterCorp, seedScanned-1, seedMaxKills, seedScanned-1, seedKills),
	} {
		var err error
		if strings.Contains(q, "$1") {
			_, err = st.Pool().Exec(ctx, q, testNow)
		} else {
			_, err = st.Pool().Exec(ctx, q)
		}
		if err != nil {
			tb.Fatalf("seed: %v\n%s", err, q)
		}
	}
	for _, d := range append(defs, "ANALYZE") {
		if _, err := st.Pool().Exec(ctx, d); err != nil {
			tb.Fatalf("seed: %v\n%s", err, d)
		}
	}
	tb.Logf("seeded %d killmails in %s", seedKills, time.Since(start).Round(time.Millisecond))

	chars := map[string]store.Character{}
	var names []string
	for i := 0; i < seedScanned; i++ {
		name := fmt.Sprintf("Capsuleer %02d", i)
		chars[strings.ToLower(name)] = store.Character{ID: int64(2000 + i), Name: name, CorporationID: hunterCorp + int64(i%10), AllianceID: 9000 + int64(i%3)}
		names = append(names, name)
	}
	return st, snap, names, chars
}

// storeResolver is the production resolver over the seeded store, so the
// name-cache query is part of what is timed. Every scanned capsuleer is
// cached with a fresh affiliation; any ESI call fails the test.
func storeResolver(tb testing.TB, st *store.Store, chars map[string]store.Character) *esi.Resolver {
	tb.Helper()
	cs := make([]store.Character, 0, len(chars))
	for _, c := range chars {
		c.AffiliationCheckedAt = testNow
		cs = append(cs, c)
	}
	if err := st.SaveCharacters(context.Background(), cs); err != nil {
		tb.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tb.Errorf("unexpected ESI call: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	tb.Cleanup(srv.Close)
	return esi.NewResolver(esi.NewClient(srv.URL, "ets-test", srv.Client()), st, func() time.Time { return testNow })
}
