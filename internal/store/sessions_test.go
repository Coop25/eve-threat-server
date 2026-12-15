package store

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/threat"
)

func addScan(t *testing.T, s *Store, session, by string, system int32, names ...string) Scan {
	t.Helper()
	sc, err := s.AddScan(context.Background(), Scan{SessionID: session, SubmittedBy: by, SystemID: system, PilotNames: names, Source: "paste"})
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

func TestPersonalCreatedOnce(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	a, err := s.PersonalSession(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.PersonalSession(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == "" || a.ID != b.ID || a.Shared || a.OwnerUserID != "u1" {
		t.Fatalf("a=%+v b=%+v", a, b)
	}
	cur, err := s.CurrentSession(ctx, "u1")
	if err != nil || cur.ID != a.ID {
		t.Fatalf("current = %+v, %v", cur, err)
	}
}

func TestShareCopiesCardsAndMovesOwner(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	p := mustSession(t)(s.PersonalSession(ctx, "owner"))
	addScan(t, s, p.ID, "owner", 1, "A")
	addScan(t, s, p.ID, "owner", 1, "B")
	addScan(t, s, p.ID, "owner", 2, "C")
	// an old scan outside the window is not copied
	if _, err := s.Pool().Exec(ctx, `INSERT INTO intel_scans (session_id, solar_system_id, pilot_names, source, created_at)
		VALUES ($1, 3, '{D}', 'paste', now() - interval '1 hour')`, p.ID); err != nil {
		t.Fatal(err)
	}
	ch, err := s.ShareFromPersonal(ctx, "owner", time.Now().Add(-15*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Shared || ch.ID == p.ID || len(ch.ShareToken) != 43 {
		t.Fatalf("channel = %+v", ch)
	}
	scans, err := s.LatestScansBySystem(ctx, ch.ID, time.Now().Add(-time.Hour))
	if err != nil || len(scans) != 2 {
		t.Fatalf("scans = %+v, %v", scans, err)
	}
	for _, sc := range scans {
		if sc.SystemID == 1 && !reflect.DeepEqual(sc.PilotNames, []string{"B"}) {
			t.Errorf("system 1 copied %v, want the newer scan", sc.PilotNames)
		}
	}
	cur, _ := s.CurrentSession(ctx, "owner")
	if cur.ID != ch.ID {
		t.Fatalf("owner not moved: %+v", cur)
	}
	if again := mustSession(t)(s.PersonalSession(ctx, "owner")); again.ID != p.ID {
		t.Fatal("personal session changed")
	}
}

func TestShareOnlyFromPersonal(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	since := time.Now().Add(-time.Minute)
	ch := mustSession(t)(s.ShareFromPersonal(ctx, "owner", since))
	if _, err := s.JoinByToken(ctx, "guest", ch.ShareToken); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ShareFromPersonal(ctx, "guest", since); !errors.Is(err, ErrNotInPersonal) {
		t.Fatalf("err = %v, want ErrNotInPersonal", err)
	}
}

func TestOneOwnedChannel(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	since := time.Now().Add(-time.Minute)
	if _, err := s.ShareFromPersonal(ctx, "owner", since); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ShareFromPersonal(ctx, "owner", since); !errors.Is(err, ErrAlreadyOwnsChannel) {
		t.Fatalf("in channel: err = %v", err)
	}
	if err := s.Leave(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ShareFromPersonal(ctx, "owner", since); !errors.Is(err, ErrAlreadyOwnsChannel) {
		t.Fatalf("after leaving: err = %v", err)
	}
}

func TestJoinAndLeave(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	ch := mustSession(t)(s.ShareFromPersonal(ctx, "owner", time.Now().Add(-time.Minute)))
	if _, err := s.JoinByToken(ctx, "guest", "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown token err = %v", err)
	}
	j, err := s.JoinByToken(ctx, "guest", ch.ShareToken)
	if err != nil || j.ID != ch.ID {
		t.Fatalf("join = %+v, %v", j, err)
	}
	if cur, _ := s.CurrentSession(ctx, "guest"); cur.ID != ch.ID {
		t.Fatalf("current = %+v", cur)
	}
	if err := s.Leave(ctx, "guest"); err != nil {
		t.Fatal(err)
	}
	cur, _ := s.CurrentSession(ctx, "guest")
	if cur.Shared || cur.OwnerUserID != "guest" {
		t.Fatalf("after leave current = %+v", cur)
	}
	// owner re-entering after leaving is allowed
	if err := s.Leave(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinByToken(ctx, "owner", ch.ShareToken); err != nil {
		t.Fatalf("owner rejoin: %v", err)
	}
}

func TestEndChannelReturnsEveryone(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	ch := mustSession(t)(s.ShareFromPersonal(ctx, "owner", time.Now().Add(-time.Minute)))
	mustSession(t)(s.JoinByToken(ctx, "g1", ch.ShareToken))
	mustSession(t)(s.JoinByToken(ctx, "g2", ch.ShareToken))
	if err := s.Leave(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	got, err := s.EndChannel(ctx, ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{"g1", "g2", "owner"}) {
		t.Fatalf("got %v", got)
	}
	if _, err := s.JoinByToken(ctx, "g3", ch.ShareToken); !errors.Is(err, ErrNotFound) {
		t.Fatalf("join ended: %v", err)
	}
	if cur, _ := s.CurrentSession(ctx, "g1"); cur.Shared {
		t.Fatalf("g1 still in channel: %+v", cur)
	}
	open, _ := s.OpenChannels(ctx)
	if len(open) != 0 {
		t.Fatalf("open = %+v", open)
	}
	if _, err := s.EndChannel(ctx, ch.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second end: %v", err)
	}
}

func TestLatestScansBySystem(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	p := mustSession(t)(s.PersonalSession(ctx, "u"))
	addScan(t, s, p.ID, "u", 5, "old")
	addScan(t, s, p.ID, "u", 5, "new")
	addScan(t, s, p.ID, "u", 0, "unk")
	got, err := s.LatestScansBySystem(ctx, p.ID, time.Now().Add(-time.Hour))
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if got[0].SystemID != 0 || got[1].SystemID != 5 || !reflect.DeepEqual(got[1].PilotNames, []string{"new"}) {
		t.Fatalf("got %+v", got)
	}
	if err := s.PruneScans(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.LatestScansBySystem(ctx, p.ID, time.Now().Add(-time.Hour)); len(got) != 0 {
		t.Fatalf("after prune %+v", got)
	}
}

func TestRemoveSystemScans(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	p := mustSession(t)(s.PersonalSession(ctx, "u"))
	q := mustSession(t)(s.PersonalSession(ctx, "v"))
	addScan(t, s, p.ID, "u", 5, "old")
	last := addScan(t, s, p.ID, "u", 5, "new")
	addScan(t, s, p.ID, "u", 6, "other")
	addScan(t, s, q.ID, "v", 5, "theirs")
	got, err := s.RemoveSystemScans(ctx, p.ID, 5)
	if err != nil || got != last.ID {
		t.Fatalf("removed up to %d, %v; want %d", got, err, last.ID)
	}
	since := time.Now().Add(-time.Hour)
	if left, _ := s.LatestScansBySystem(ctx, p.ID, since); len(left) != 1 || left[0].SystemID != 6 {
		t.Fatalf("left %+v", left)
	}
	if theirs, _ := s.LatestScansBySystem(ctx, q.ID, since); len(theirs) != 1 || theirs[0].SystemID != 5 {
		t.Fatalf("other session's scans %+v", theirs)
	}
	if got, err := s.RemoveSystemScans(ctx, p.ID, 5); got != 0 || err != nil {
		t.Fatalf("second removal %d, %v", got, err)
	}
}

func TestSettingsDefaults(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	got, err := s.GetSettings(ctx, "u")
	if err != nil || got.Settings != threat.DefaultSettings() || got.AlertSound {
		t.Fatalf("defaults = %+v, %v", got, err)
	}
	want := UserSettings{Settings: threat.DefaultSettings(), AlertSound: true}
	want.Window = 7 * 24 * time.Hour
	want.SpaceFilter = "nullsec"
	want.IncludePadding = false
	want.HighThreatKills = 5
	want.NearbyJumps = 4
	if err := s.SaveSettings(ctx, "u", want); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetSettings(ctx, "u"); got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
	for name, mod := range map[string]func(*UserSettings){
		"window": func(u *UserSettings) { u.Window = time.Hour },
		"space":  func(u *UserSettings) { u.SpaceFilter = "deep" },
		"kills":  func(u *UserSettings) { u.HighThreatKills = 0 },
		"ganks":  func(u *UserSettings) { u.HighThreatGanks = 0 },
		"nearby": func(u *UserSettings) { u.NearbyJumps = 11 },
		"near-":  func(u *UserSettings) { u.NearbyJumps = -1 },
	} {
		bad := want
		mod(&bad)
		if err := s.SaveSettings(ctx, "u", bad); !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("%s: err = %v, want ErrInvalidSettings", name, err)
		}
	}
}

func TestRemovedOwnerEndsChannel(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, err := s.AddUser(ctx, "owner", true, false); err != nil {
		t.Fatal(err)
	}
	ch := mustSession(t)(s.ShareFromPersonal(ctx, "owner", time.Now().Add(-time.Minute)))
	mustSession(t)(s.JoinByToken(ctx, "guest", ch.ShareToken))
	owned, err := s.ChannelsOwnedBy(ctx, "owner")
	if err != nil || len(owned) != 1 || owned[0].ID != ch.ID {
		t.Fatalf("owned = %+v, %v", owned, err)
	}
	members, _ := s.ChannelMembers(ctx, ch.ID)
	if len(members) != 2 {
		t.Fatalf("members = %v", members)
	}
	if err := s.RemoveUser(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if open, _ := s.OpenChannels(ctx); len(open) != 0 {
		t.Fatalf("open = %+v", open)
	}
	if cur, _ := s.CurrentSession(ctx, "guest"); cur.Shared {
		t.Fatalf("guest still in channel: %+v", cur)
	}
	if m, _ := s.ChannelMembers(ctx, ch.ID); len(m) != 0 {
		t.Fatalf("members left: %v", m)
	}
}

func TestRemovedMemberLeavesChannel(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, err := s.AddUser(ctx, "guest", true, false); err != nil {
		t.Fatal(err)
	}
	ch := mustSession(t)(s.ShareFromPersonal(ctx, "owner", time.Now().Add(-time.Minute)))
	mustSession(t)(s.JoinByToken(ctx, "guest", ch.ShareToken))
	if err := s.RemoveUser(ctx, "guest"); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.ChannelMembers(ctx, ch.ID); !reflect.DeepEqual(m, []string{"owner"}) {
		t.Fatalf("members = %v", m)
	}
	if open, _ := s.OpenChannels(ctx); len(open) != 1 {
		t.Fatal("channel should keep running")
	}
}

func TestOwnerLeaveKeepsChannelRunning(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	ch := mustSession(t)(s.ShareFromPersonal(ctx, "owner", time.Now().Add(-time.Minute)))
	mustSession(t)(s.JoinByToken(ctx, "g1", ch.ShareToken))
	if err := s.Leave(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.ChannelMembers(ctx, ch.ID); !reflect.DeepEqual(m, []string{"g1"}) {
		t.Fatalf("members = %v", m)
	}
	open, _ := s.OpenChannels(ctx)
	if len(open) != 1 || open[0].EndedAt != nil {
		t.Fatalf("open = %+v", open)
	}
	if cur, _ := s.CurrentSession(ctx, "g1"); cur.ID != ch.ID {
		t.Fatalf("g1 current = %+v", cur)
	}
}

func mustSession(t *testing.T) func(Session, error) Session {
	return func(x Session, err error) Session {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
}

func TestCurrentSessionNeverDropsLiveMembership(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	ch := mustSession(t)(s.ShareFromPersonal(ctx, "owner", time.Now().Add(-time.Minute)))
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = s.CurrentSession(ctx, "guest")
				}
			}
		}()
	}
	for i := 0; i < 20; i++ {
		mustSession(t)(s.JoinByToken(ctx, "guest", ch.ShareToken))
		if cur := mustSession(t)(s.CurrentSession(ctx, "guest")); cur.ID != ch.ID {
			t.Fatalf("iteration %d: live membership dropped, current = %+v", i, cur)
		}
		if err := s.Leave(ctx, "guest"); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
}

func TestConcurrentShareOneWinner(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.ShareFromPersonal(ctx, "owner", time.Now().Add(-time.Minute))
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrAlreadyOwnsChannel):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d shares succeeded, want 1", ok)
	}
}

func TestConcurrentFirstPersonalSession(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	const n = 8
	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x, err := s.PersonalSession(ctx, "u")
			if err != nil {
				t.Error(err)
			}
			ids[i] = x.ID
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("ids differ: %v", ids)
		}
	}
}
