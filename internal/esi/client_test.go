package esi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

const testUA = "eve-threat-server/test (+https://github.com/Coop25/eve-threat-server)"

// fakeESI serves the three bulk endpoints and counts requests per path.
type fakeESI struct {
	srv        *httptest.Server
	mu         sync.Mutex
	calls      map[string]int
	chars      map[string]int64   // lower name -> id
	canon      map[int64]string   // id -> canonical name
	affs       map[int64][2]int64 // id -> corp, alliance
	ents       map[int64]string   // corp/alliance names
	failPath   string
	namesAsked []int64
	status     int               // when non-zero, every request returns it
	header     map[string]string // extra response headers
	invalid    map[int64]bool    // /universe/names/ 404s a request holding any of these
	cats       map[int64]string  // /universe/names/ categories ("x" when unset)
}

func newFakeESI(t *testing.T) *fakeESI {
	f := &fakeESI{calls: map[string]int{}, chars: map[string]int64{}, canon: map[int64]string{}, affs: map[int64][2]int64{}, ents: map[int64]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls[r.URL.Path]++
		if r.Header.Get("User-Agent") != testUA {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		for k, v := range f.header {
			w.Header().Set(k, v)
		}
		if f.status != 0 || (f.failPath != "" && f.failPath == r.URL.Path) {
			if f.status == 0 {
				http.Error(w, "boom", http.StatusBadGateway)
				return
			}
			http.Error(w, "boom", f.status)
			return
		}
		switch r.URL.Path {
		case "/universe/ids/":
			var names []string
			_ = json.NewDecoder(r.Body).Decode(&names)
			var res []map[string]any
			for _, n := range names {
				if id, ok := f.chars[strings.ToLower(n)]; ok {
					res = append(res, map[string]any{"id": id, "name": f.canon[id]})
				}
			}
			if res == nil {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"No matches"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"characters": res, "systems": []any{}})
		case "/characters/affiliation/":
			var ids []int64
			_ = json.NewDecoder(r.Body).Decode(&ids)
			var res []map[string]any
			for _, id := range ids {
				a := f.affs[id]
				m := map[string]any{"character_id": id, "corporation_id": a[0]}
				if a[1] != 0 {
					m["alliance_id"] = a[1]
				}
				res = append(res, m)
			}
			_ = json.NewEncoder(w).Encode(res)
		case "/universe/names/":
			var ids []int64
			_ = json.NewDecoder(r.Body).Decode(&ids)
			f.namesAsked = append(f.namesAsked, ids...)
			for _, id := range ids {
				if f.invalid[id] {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":"Ensure all IDs are valid before resolving."}`))
					return
				}
			}
			var res []map[string]any
			for _, id := range ids {
				name, ok := f.ents[id]
				if !ok {
					name = f.canon[id]
				}
				cat := f.cats[id]
				if cat == "" {
					cat = "x"
				}
				res = append(res, map[string]any{"id": id, "name": name, "category": cat})
			}
			_ = json.NewEncoder(w).Encode(res)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeESI) addChar(id int64, name string, corp, alliance int64) {
	f.chars[strings.ToLower(name)] = id
	f.canon[id] = name
	f.affs[id] = [2]int64{corp, alliance}
}

func (f *fakeESI) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[path]
}

func (f *fakeESI) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		n += c
	}
	return n
}

func TestResolveNamesChunks(t *testing.T) {
	f := newFakeESI(t)
	names := make([]string, 1200)
	for i := range names {
		names[i] = fmt.Sprintf("Pilot %d", i)
		f.addChar(int64(1000+i), names[i], 1, 0)
	}
	c := NewClient(f.srv.URL, testUA, nil)
	got, err := c.ResolveNames(context.Background(), names)
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count("/universe/ids/"); n != 3 {
		t.Fatalf("requests = %d, want 3", n)
	}
	if len(got) != 1200 || got["pilot 7"] != 1007 {
		t.Fatalf("got %d entries, pilot 7 = %d", len(got), got["pilot 7"])
	}
}

func TestResolveNamesNoneResolvedIsNotAnError(t *testing.T) {
	f := newFakeESI(t)
	c := NewClient(f.srv.URL, testUA, nil)
	got, err := c.ResolveNames(context.Background(), []string{"Nobody"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v err %v", got, err)
	}
}

func TestAffiliationsAndNamesChunk(t *testing.T) {
	f := newFakeESI(t)
	ids := make([]int64, 2500)
	for i := range ids {
		ids[i] = int64(i + 1)
		f.affs[ids[i]] = [2]int64{5, 0}
		f.ents[ids[i]] = "x"
	}
	c := NewClient(f.srv.URL, testUA, nil)
	affs, err := c.Affiliations(context.Background(), ids)
	if err != nil || len(affs) != 2500 || affs[3].CorporationID != 5 {
		t.Fatalf("affs %d err %v", len(affs), err)
	}
	if n := f.count("/characters/affiliation/"); n != 3 {
		t.Fatalf("affiliation requests = %d", n)
	}
	names, err := c.Names(context.Background(), ids)
	if err != nil || len(names) != 2500 {
		t.Fatalf("names %d err %v", len(names), err)
	}
	if n := f.count("/universe/names/"); n != 3 {
		t.Fatalf("names requests = %d", n)
	}
}

func TestErrorLimitPauses(t *testing.T) {
	f := newFakeESI(t)
	f.header = map[string]string{"X-ESI-Error-Limit-Remain": "5", "X-ESI-Error-Limit-Reset": "3"}
	now := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
	var slept []time.Duration
	c := NewClient(f.srv.URL, testUA, nil)
	c.Now = func() time.Time { return now }
	c.Sleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		now = now.Add(d)
		return nil
	}
	if _, err := c.Names(context.Background(), []int64{1}); err != nil {
		t.Fatal(err)
	}
	if len(slept) != 0 {
		t.Fatalf("first call slept %v", slept)
	}
	if _, err := c.Names(context.Background(), []int64{1}); err != nil {
		t.Fatal(err)
	}
	if len(slept) != 1 || slept[0] != 3*time.Second {
		t.Fatalf("slept %v, want [3s]", slept)
	}
}

func TestHealthyErrorLimitDoesNotPause(t *testing.T) {
	f := newFakeESI(t)
	f.header = map[string]string{"X-ESI-Error-Limit-Remain": "50", "X-ESI-Error-Limit-Reset": "30"}
	c := NewClient(f.srv.URL, testUA, nil)
	c.Sleep = func(context.Context, time.Duration) error { t.Error("slept"); return nil }
	for i := 0; i < 2; i++ {
		if _, err := c.Names(context.Background(), []int64{1}); err != nil {
			t.Fatal(err)
		}
	}
}

func newResolver(t *testing.T, f *fakeESI, now func() time.Time) (*Resolver, *store.Store) {
	st := store.NewTestStore(t)
	return NewResolver(NewClient(f.srv.URL, testUA, nil), st, now), st
}

func TestResolverUsesCache(t *testing.T) {
	f := newFakeESI(t)
	f.addChar(1, "Alice Pilot", 10, 100)
	f.ents[10], f.ents[100] = "Corp A", "Alliance A"
	r, st := newResolver(t, f, nil)
	ctx := context.Background()

	found, unresolved, err := r.Resolve(ctx, []string{"alice pilot", "Ghost"})
	if err != nil || len(found) != 1 || len(unresolved) != 1 || unresolved[0] != "Ghost" {
		t.Fatalf("found %+v unresolved %v err %v", found, unresolved, err)
	}
	if c := found[0]; c.ID != 1 || c.Name != "Alice Pilot" || c.CorporationID != 10 || c.AllianceID != 100 {
		t.Fatalf("char %+v", found[0])
	}
	ents, _ := st.EntityNames(ctx, []int64{10, 100})
	if ents[10] != "Corp A" || ents[100] != "Alliance A" {
		t.Fatalf("entities %v", ents)
	}
	if entityKind(t, st, 10) != "corporation" || entityKind(t, st, 100) != "alliance" {
		t.Fatal("entity kinds not saved")
	}

	before := f.total()
	found, _, err = r.Resolve(ctx, []string{"ALICE PILOT"})
	if err != nil || len(found) != 1 || found[0].ID != 1 {
		t.Fatalf("second: %+v %v", found, err)
	}
	if f.total() != before {
		t.Fatalf("second call made %d ESI requests", f.total()-before)
	}
}

func TestResolverKeepsInputOrder(t *testing.T) {
	f := newFakeESI(t)
	f.addChar(1, "Aaa", 10, 0)
	f.addChar(2, "Bbb", 10, 0)
	r, _ := newResolver(t, f, nil)
	found, unresolved, err := r.Resolve(context.Background(), []string{"Bbb", "Nope", "Aaa", "bbb"})
	if err != nil || len(found) != 2 || found[0].ID != 2 || found[1].ID != 1 || len(unresolved) != 1 {
		t.Fatalf("found %+v unresolved %v err %v", found, unresolved, err)
	}
}

func TestResolverRefreshesStaleAffiliation(t *testing.T) {
	f := newFakeESI(t)
	f.addChar(1, "Alice Pilot", 10, 100)
	f.ents[10], f.ents[100], f.ents[11] = "Corp A", "Alliance A", "Corp B"
	now := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
	r, _ := newResolver(t, f, func() time.Time { return now })
	ctx := context.Background()
	if _, _, err := r.Resolve(ctx, []string{"Alice Pilot"}); err != nil {
		t.Fatal(err)
	}

	// Within the TTL: no affiliation request.
	now = now.Add(23 * time.Hour)
	affBefore := f.count("/characters/affiliation/")
	if _, _, err := r.Resolve(ctx, []string{"Alice Pilot"}); err != nil {
		t.Fatal(err)
	}
	if f.count("/characters/affiliation/") != affBefore {
		t.Fatal("fresh affiliation was refreshed")
	}

	// Past the TTL: she moved corps and left the alliance.
	f.mu.Lock()
	f.affs[1] = [2]int64{11, 0}
	f.mu.Unlock()
	now = now.Add(2 * time.Hour)
	found, _, err := r.Resolve(ctx, []string{"Alice Pilot"})
	if err != nil || len(found) != 1 {
		t.Fatalf("found %+v err %v", found, err)
	}
	if c := found[0]; c.CorporationID != 11 || c.AllianceID != 0 || !c.AffiliationCheckedAt.Equal(now) {
		t.Fatalf("not refreshed: %+v", c)
	}
	if f.count("/universe/ids/") != 1 {
		t.Fatal("known name was re-resolved")
	}
}

func TestResolverESIDownReturnsUnresolved(t *testing.T) {
	f := newFakeESI(t)
	f.status = http.StatusBadGateway
	r, _ := newResolver(t, f, nil)
	names := []string{"Alice Pilot", "Bob"}
	found, unresolved, err := r.Resolve(context.Background(), names)
	if err != nil || len(found) != 0 {
		t.Fatalf("found %+v err %v", found, err)
	}
	if len(unresolved) != 2 || unresolved[0] != names[0] || unresolved[1] != names[1] {
		t.Fatalf("unresolved %v", unresolved)
	}
}

func TestResolverESIDownServesStaleCache(t *testing.T) {
	f := newFakeESI(t)
	f.addChar(1, "Alice Pilot", 10, 100)
	now := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
	r, _ := newResolver(t, f, func() time.Time { return now })
	ctx := context.Background()
	if _, _, err := r.Resolve(ctx, []string{"Alice Pilot"}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.status = http.StatusBadGateway
	f.mu.Unlock()
	now = now.Add(25 * time.Hour)
	found, unresolved, err := r.Resolve(ctx, []string{"Alice Pilot", "Bob"})
	if err != nil || len(found) != 1 || found[0].CorporationID != 10 || len(unresolved) != 1 {
		t.Fatalf("found %+v unresolved %v err %v", found, unresolved, err)
	}
}

func TestResolverKeepsCanonicalNameFromIDs(t *testing.T) {
	f := newFakeESI(t)
	f.addChar(1, "Alice Pilot", 10, 100)
	f.ents[10], f.ents[100] = "Corp A", "Alliance A"
	r, st := newResolver(t, f, nil)
	found, _, err := r.Resolve(context.Background(), []string{"aLiCe pIlOt"})
	if err != nil || len(found) != 1 || found[0].Name != "Alice Pilot" {
		t.Fatalf("found %+v err %v", found, err)
	}
	for _, id := range f.namesAsked {
		if id == 1 {
			t.Fatalf("character id requested from /universe/names/: %v", f.namesAsked)
		}
	}
	cached, _ := st.CachedCharacters(context.Background(), []string{"alice pilot"})
	if cached["alice pilot"].Name != "Alice Pilot" {
		t.Fatalf("cached %+v", cached)
	}
}

func TestResolverNamesFailureKeepsCharacterNames(t *testing.T) {
	f := newFakeESI(t)
	f.addChar(1, "Alice Pilot", 10, 100)
	f.failPath = "/universe/names/"
	r, _ := newResolver(t, f, nil)
	found, unresolved, err := r.Resolve(context.Background(), []string{"alice pilot"})
	if err != nil || len(found) != 1 || len(unresolved) != 0 || found[0].Name != "Alice Pilot" {
		t.Fatalf("found %+v unresolved %v err %v", found, unresolved, err)
	}
}

func TestErrorLimitDefaultsResetWhenMissing(t *testing.T) {
	for _, reset := range []string{"", "0", "-4", "junk"} {
		f := newFakeESI(t)
		f.header = map[string]string{"X-ESI-Error-Limit-Remain": "3"}
		if reset != "" {
			f.header["X-ESI-Error-Limit-Reset"] = reset
		}
		now := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
		var slept []time.Duration
		c := NewClient(f.srv.URL, testUA, nil)
		c.Now = func() time.Time { return now }
		c.Sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); now = now.Add(d); return nil }
		for i := 0; i < 2; i++ {
			if _, err := c.Names(context.Background(), []int64{1}); err != nil {
				t.Fatal(err)
			}
		}
		if len(slept) != 1 || slept[0] != 60*time.Second {
			t.Fatalf("reset %q: slept %v, want [60s]", reset, slept)
		}
	}
}

func TestResolverCachedMakesNoESICall(t *testing.T) {
	f := newFakeESI(t)
	f.addChar(1, "Alice Pilot", 10, 100)
	now := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
	r, _ := newResolver(t, f, func() time.Time { return now })
	ctx := context.Background()
	if _, _, err := r.Resolve(ctx, []string{"Alice Pilot"}); err != nil {
		t.Fatal(err)
	}
	// Hours later the affiliation is stale; Cached still uses it as it is.
	now = now.Add(25 * time.Hour)
	before := f.total()
	found, missing, err := r.Cached(ctx, []string{"Ghost", "alice pilot", "ALICE PILOT", "ghost", "Bob"})
	if err != nil {
		t.Fatal(err)
	}
	if f.total() != before {
		t.Fatalf("Cached made %d ESI requests", f.total()-before)
	}
	if len(found) != 1 || found[0].ID != 1 || found[0].Name != "Alice Pilot" || found[0].CorporationID != 10 {
		t.Fatalf("found %+v", found)
	}
	if fmt.Sprint(missing) != "[Ghost Bob]" {
		t.Fatalf("missing %v, want [Ghost Bob] (distinct, input order)", missing)
	}
}

func TestResolverResolvesManyNamesInBatches(t *testing.T) {
	f := newFakeESI(t)
	f.addChar(1, "Alice Pilot", 10, 0)
	r, _ := newResolver(t, f, nil)
	ctx := context.Background()
	if _, _, err := r.Resolve(ctx, []string{"Alice Pilot"}); err != nil {
		t.Fatal(err)
	}
	// 1,200 new names (three /universe/ids/ batches) plus one cached name.
	names := []string{"Alice Pilot"}
	for i := range 1200 {
		n := fmt.Sprintf("Pilot %d", i)
		names = append(names, n)
		if i%2 == 0 {
			f.addChar(int64(1000+i), n, 10, 0)
		}
	}
	found, unresolved, err := r.Resolve(ctx, names)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 601 || len(unresolved) != 600 {
		t.Fatalf("found %d unresolved %d", len(found), len(unresolved))
	}
}

// entityKind reads an entity's stored kind.
func entityKind(t *testing.T, st *store.Store, id int64) string {
	t.Helper()
	var kind string
	if err := st.Pool().QueryRow(context.Background(), `SELECT kind FROM entities WHERE id = $1`, id).Scan(&kind); err != nil {
		t.Fatal(err)
	}
	return kind
}
