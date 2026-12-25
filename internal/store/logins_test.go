package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

const (
	acctA = "111111111111111111"
	acctB = "eve:90000001"
	acctC = "eve:90000002"
)

func TestLinkFreshLogin(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, err := s.AddUser(ctx, acctA, true, false); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAccessRequest(ctx, DiscordUser{ID: acctB, Username: "Alt"}); err != nil {
		t.Fatal(err)
	}
	res, err := s.LinkLogin(ctx, acctA, DiscordUser{ID: acctB, Username: "Alt One", AvatarURL: "p"})
	if err != nil || res.Already || res.Absorbed != "" {
		t.Fatalf("link = %+v, %v", res, err)
	}
	reqs, _ := s.ListAccessRequests(ctx)
	if len(reqs) != 0 {
		t.Fatalf("access request kept: %+v", reqs)
	}
	ls, err := s.ListLogins(ctx, acctA)
	if err != nil || len(ls) != 1 || ls[0].LoginID != acctB || ls[0].Username != "Alt One" {
		t.Fatalf("logins = %+v, %v", ls, err)
	}
	u, linked, err := s.TouchLinkedLogin(ctx, DiscordUser{ID: acctB, Username: "Alt Renamed"})
	if err != nil || !linked || u.UserID != acctA || !u.CanLookup || u.LastActiveAt.IsZero() {
		t.Fatalf("touch = %+v, %v, %v", u, linked, err)
	}
	if acct, ok, _ := s.AccountForLogin(ctx, acctB); !ok || acct != acctA {
		t.Fatalf("account for login = %q, %v", acct, ok)
	}
	if _, linked, _ := s.TouchLinkedLogin(ctx, DiscordUser{ID: acctC}); linked {
		t.Fatal("an unlinked login must not resolve")
	}
	res, err = s.LinkLogin(ctx, acctA, DiscordUser{ID: acctB})
	if err != nil || !res.Already {
		t.Fatalf("relink = %+v, %v", res, err)
	}
	if _, err := s.AddUser(ctx, acctB, true, false); !errors.Is(err, ErrLoginLinked) {
		t.Fatalf("add linked login = %v", err)
	}
}

func TestLinkRemovedLoginRefused(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	for _, id := range []string{acctA, acctB} {
		if _, err := s.AddUser(ctx, id, true, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RemoveUser(ctx, acctB); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkLogin(ctx, acctA, DiscordUser{ID: acctB}); !errors.Is(err, ErrLoginRemoved) {
		t.Fatalf("link removed = %v", err)
	}
	if _, err := s.LinkLogin(ctx, "999999999999999999", DiscordUser{ID: acctC}); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("link to missing account = %v", err)
	}
}

func TestLinkMergesAccount(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, err := s.AddUser(ctx, acctA, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddUser(ctx, acctB, false, true); err != nil {
		t.Fatal(err)
	}
	// B has its own linked alt, settings, standings, a token and personal intel.
	if _, err := s.LinkLogin(ctx, acctB, DiscordUser{ID: acctC, Username: "Alt Two"}); err != nil {
		t.Fatal(err)
	}
	bs, _ := s.GetSettings(ctx, acctB)
	bs.HighThreatKills = 42
	if err := s.SaveSettings(ctx, acctB, bs); err != nil {
		t.Fatal(err)
	}
	put := func(owner string, id int64, note string) {
		t.Helper()
		if _, err := s.PutStanding(ctx, StandingEntry{OwnerUserID: owner, Kind: "character", EntityID: id,
			Name: "X", Standing: "blue", Note: note}); err != nil {
			t.Fatal(err)
		}
	}
	put(acctA, 1, "mine")
	put(acctB, 1, "theirs")
	put(acctB, 2, "theirs")
	plain, _, err := s.CreateToken(ctx, acctB, "desk", TokenPerms{Scan: true})
	if err != nil {
		t.Fatal(err)
	}
	bp, _ := s.PersonalSession(ctx, acctB)
	if _, err := s.AddScan(ctx, Scan{SessionID: bp.ID, SubmittedBy: acctB, SystemID: 30000142,
		PilotNames: []string{"Someone"}, Source: "paste"}); err != nil {
		t.Fatal(err)
	}

	yes := true
	if _, err := s.PatchUserPermissions(ctx, acctB, PermissionPatch{ReadAPI: &yes}); err != nil {
		t.Fatal(err)
	}

	// Linking B's alt merges all of B into A.
	res, err := s.LinkLogin(ctx, acctA, DiscordUser{ID: acctC, Username: "Alt Two"})
	if err != nil || res.Absorbed != acctB {
		t.Fatalf("link = %+v, %v", res, err)
	}
	if _, found, _ := s.GetUser(ctx, acctB); found {
		t.Fatal("absorbed account must be deleted")
	}
	a, _, _ := s.GetUser(ctx, acctA)
	if !a.CanLookup || !a.CanManageUsers || !a.CanReadAPI {
		t.Fatalf("permissions not combined: %+v", a)
	}
	got, _ := s.GetSettings(ctx, acctA)
	if got.HighThreatKills != 42 {
		t.Fatalf("B's settings should move when A has none: %+v", got)
	}
	ls, _ := s.ListLogins(ctx, acctA)
	ids := map[string]bool{}
	for _, l := range ls {
		ids[l.LoginID] = true
	}
	if len(ls) != 2 || !ids[acctB] || !ids[acctC] {
		t.Fatalf("logins = %+v", ls)
	}
	st, _ := s.ListStandings(ctx, acctA)
	if len(st) != 2 {
		t.Fatalf("standings = %+v", st)
	}
	for _, e := range st {
		if e.EntityID == 1 && e.Note != "mine" {
			t.Fatalf("A's entry must win: %+v", e)
		}
	}
	if auth, err := s.UserForToken(ctx, plain); err != nil || auth.UserID != acctA {
		t.Fatalf("token auth = %+v, %v", auth, err)
	}
	ap, _ := s.PersonalSession(ctx, acctA)
	scans, _ := s.LatestScansBySystem(ctx, ap.ID, time.Now().Add(-time.Hour))
	if len(scans) != 1 {
		t.Fatalf("personal scans = %+v", scans)
	}

	// Signing in as B now opens A.
	if u, linked, _ := s.TouchLinkedLogin(ctx, DiscordUser{ID: acctB}); !linked || u.UserID != acctA {
		t.Fatalf("B sign-in = %+v, %v", u, linked)
	}
}

// A read token suspended because its owner lacks can_read_api works again once
// the owner is merged into an account that has it; a revoked one does not.
func TestLinkMergeResumesReadToken(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	for _, id := range []string{acctA, acctB} {
		if _, err := s.AddUser(ctx, id, true, false); err != nil {
			t.Fatal(err)
		}
	}
	yes := true
	if _, err := s.PatchUserPermissions(ctx, acctA, PermissionPatch{ReadAPI: &yes}); err != nil {
		t.Fatal(err)
	}
	perms := TokenPerms{ReadKills: true}
	plain, _, err := s.CreateToken(ctx, acctB, "map", perms)
	if err != nil {
		t.Fatal(err)
	}
	revoked, tok, err := s.CreateToken(ctx, acctB, "old map", perms)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken(ctx, tok.ID, acctB, false); err != nil {
		t.Fatal(err)
	}
	if auth, err := s.UserForToken(ctx, plain); err != nil || auth.OwnerReadAPI {
		t.Fatalf("before the merge = %+v, %v", auth, err)
	}
	if res, err := s.LinkLogin(ctx, acctA, DiscordUser{ID: acctB}); err != nil || res.Absorbed != acctB {
		t.Fatalf("link = %+v, %v", res, err)
	}
	if auth, err := s.UserForToken(ctx, plain); err != nil || auth.UserID != acctA || auth.Perms != perms || !auth.OwnerReadAPI {
		t.Fatalf("after the merge = %+v, %v", auth, err)
	}
	if _, err := s.UserForToken(ctx, revoked); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("revoked token after the merge = %v, want ErrTokenInvalid", err)
	}
}

func TestLinkMergeKeepsSettingsAndChannels(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	const member = "222222222222222222"
	for _, id := range []string{acctA, acctB, member} {
		if _, err := s.AddUser(ctx, id, true, false); err != nil {
			t.Fatal(err)
		}
	}
	as, _ := s.GetSettings(ctx, acctA)
	as.HighThreatKills = 7
	_ = s.SaveSettings(ctx, acctA, as)
	bs, _ := s.GetSettings(ctx, acctB)
	bs.HighThreatKills = 42
	_ = s.SaveSettings(ctx, acctB, bs)

	// Both own an open channel; member is in B's.
	if _, err := s.ShareFromPersonal(ctx, acctA, time.Now()); err != nil {
		t.Fatal(err)
	}
	bc, err := s.ShareFromPersonal(ctx, acctB, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinByToken(ctx, member, bc.ShareToken); err != nil {
		t.Fatal(err)
	}

	res, err := s.LinkLogin(ctx, acctA, DiscordUser{ID: acctB})
	if err != nil || res.Absorbed != acctB {
		t.Fatalf("link = %+v, %v", res, err)
	}
	got, _ := s.GetSettings(ctx, acctA)
	if got.HighThreatKills != 7 {
		t.Fatalf("A's settings must win: %+v", got)
	}
	notified := map[string]bool{}
	for _, u := range res.Notify {
		notified[u] = true
	}
	if !notified[acctA] || !notified[member] {
		t.Fatalf("notify = %v", res.Notify)
	}
	open, _ := s.ChannelsOwnedBy(ctx, acctA)
	if len(open) != 1 {
		t.Fatalf("A should own one open channel, got %+v", open)
	}
	if cur, _ := s.CurrentSession(ctx, member); cur.Shared {
		t.Fatalf("member should be back in their personal session: %+v", cur)
	}
}

func TestLinkMergeMovesOpenChannel(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	for _, id := range []string{acctA, acctB} {
		if _, err := s.AddUser(ctx, id, true, false); err != nil {
			t.Fatal(err)
		}
	}
	bc, err := s.ShareFromPersonal(ctx, acctB, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkLogin(ctx, acctA, DiscordUser{ID: acctB}); err != nil {
		t.Fatal(err)
	}
	open, _ := s.ChannelsOwnedBy(ctx, acctA)
	if len(open) != 1 || open[0].ID != bc.ID {
		t.Fatalf("B's channel should move to A: %+v", open)
	}
	if cur, _ := s.CurrentSession(ctx, acctA); cur.ID != bc.ID {
		t.Fatalf("A should be in the moved channel: %+v", cur)
	}
}

func TestUnlinkLogin(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, err := s.AddUser(ctx, acctA, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkLogin(ctx, acctA, DiscordUser{ID: acctB}); err != nil {
		t.Fatal(err)
	}
	if err := s.UnlinkLogin(ctx, "999999999999999999", acctB); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unlink from other account = %v", err)
	}
	if err := s.UnlinkLogin(ctx, acctA, acctB); err != nil {
		t.Fatal(err)
	}
	if _, linked, _ := s.TouchLinkedLogin(ctx, DiscordUser{ID: acctB}); linked {
		t.Fatal("unlinked login still resolves")
	}
	// Removing an account drops its links.
	_, _ = s.LinkLogin(ctx, acctA, DiscordUser{ID: acctC})
	if err := s.RemoveUser(ctx, acctA); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.AllLogins(ctx); len(all) != 0 {
		t.Fatalf("links survive removal: %+v", all)
	}
}
