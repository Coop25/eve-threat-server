package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCreateTokenRequiresUser(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, _, err := s.CreateToken(ctx, "999", "pc", TokenPerms{Scan: true}); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("CreateToken for unknown user = %v, want ErrUserNotFound", err)
	}
	// A removed user cannot mint a token either (the RemoveUser/CreateToken race).
	if _, err := s.AddUser(ctx, "42", true, false); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveUser(ctx, "42"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateToken(ctx, "42", "pc", TokenPerms{Scan: true}); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("CreateToken for removed user = %v, want ErrUserNotFound", err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM api_tokens`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("tokens stored = %d, %v", n, err)
	}
}

func TestUserForTokenWithoutUserRowIsInvalid(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, err := s.AddUser(ctx, "42", true, false); err != nil {
		t.Fatal(err)
	}
	plain, _, err := s.CreateToken(ctx, "42", "pc", TokenPerms{Scan: true})
	if err != nil {
		t.Fatal(err)
	}
	// Row gone without the removal hook having run: still 401, never 403.
	if _, err := s.pool.Exec(ctx, `DELETE FROM app_users WHERE user_id = '42'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserForToken(ctx, plain); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("UserForToken = %v, want ErrTokenInvalid", err)
	}
}

func TestTokenPermsStored(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, err := s.AddUser(ctx, "42", true, false); err != nil {
		t.Fatal(err)
	}
	want := TokenPerms{Scan: false, ReadKills: true}
	plain, tok, err := s.CreateToken(ctx, "42", "map", want)
	if err != nil || tok.Perms != want {
		t.Fatalf("create = %+v, %v", tok, err)
	}
	toks, err := s.ListTokens(ctx, "42")
	if err != nil || len(toks) != 1 || toks[0].Perms != want {
		t.Fatalf("list = %+v, %v", toks, err)
	}
	auth, err := s.UserForToken(ctx, plain)
	if err != nil || auth != (TokenAuth{UserID: "42", TokenID: tok.ID, Perms: want, OwnerLookup: true}) {
		t.Fatalf("auth = %+v, %v", auth, err)
	}
	yes, no := true, false
	if _, err := s.PatchUserPermissions(ctx, "42", PermissionPatch{Lookup: &no, ReadAPI: &yes}); err != nil {
		t.Fatal(err)
	}
	auth, err = s.UserForToken(ctx, plain)
	if err != nil || auth != (TokenAuth{UserID: "42", TokenID: tok.ID, Perms: want, OwnerReadAPI: true}) {
		t.Fatalf("auth after patch = %+v, %v", auth, err)
	}
}

func TestTokenPrefix(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, err := s.AddUser(ctx, "42", true, false); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		perms  TokenPerms
		prefix string
	}{
		{TokenPerms{Scan: true}, "ets_"},
		{TokenPerms{Scan: true, ReadKills: true}, "ets_"},
		{TokenPerms{ReadKills: true}, "etsr_"},
	} {
		plain, _, err := s.CreateToken(ctx, "42", "pc", tc.perms)
		if err != nil || !strings.HasPrefix(plain, tc.prefix) {
			t.Fatalf("%+v: token starts %.5q, %v", tc.perms, plain, err)
		}
		if auth, err := s.UserForToken(ctx, plain); err != nil || auth.Perms != tc.perms {
			t.Fatalf("%+v: auth = %+v, %v", tc.perms, auth, err)
		}
		// Servers from before token permissions make exactly this check, and
		// must refuse a token that cannot send scans.
		if old := len(plain) == 47 && strings.HasPrefix(plain, "ets_"); old != tc.perms.Scan {
			t.Fatalf("%+v: old check = %v", tc.perms, old)
		}
		// The secret under the other prefix, or cut short, is not the token.
		other := "etsr_"
		if tc.prefix == other {
			other = "ets_"
		}
		for _, bad := range []string{other + strings.TrimPrefix(plain, tc.prefix), plain[:len(plain)-1], plain + "a"} {
			if _, err := s.UserForToken(ctx, bad); !errors.Is(err, ErrTokenInvalid) {
				t.Fatalf("%+v: altered token = %v, want ErrTokenInvalid", tc.perms, err)
			}
		}
	}
}

// A database from before migration 026: its tokens only send scans.
func TestTokenUpgrade(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	plain := "ets_" + strings.Repeat("a", 43)
	for _, q := range []string{
		`ALTER TABLE api_tokens DROP COLUMN can_scan, DROP COLUMN can_read_kills`,
		`ALTER TABLE app_users DROP COLUMN can_read_api`,
		`INSERT INTO app_users (user_id, can_lookup, session_version) VALUES ('42', TRUE, 1)`,
		`INSERT INTO api_tokens (id, user_id, name, token_hash) VALUES ('old', '42', 'pc', '` + hashToken(plain) + `')`,
	} {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM schema_migrations WHERE name = '026_token_permissions.sql'`)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("forget 026: %v, %v", tag, err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	auth, err := s.UserForToken(ctx, plain)
	if err != nil || auth != (TokenAuth{UserID: "42", TokenID: "old", Perms: TokenPerms{Scan: true}, OwnerLookup: true}) {
		t.Fatalf("auth = %+v, %v", auth, err)
	}
}
