package store

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestUserVersionsAndRemoval(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	const id = "123456789012345678"

	u, err := s.AddUser(ctx, id, true, false)
	if err != nil || u.SessionVersion != 1 || !u.CanLookup {
		t.Fatalf("add = %+v, %v", u, err)
	}
	if err := s.UpdateUserPermissions(ctx, id, true, true); err != nil {
		t.Fatal(err)
	}
	u, _, _ = s.GetUser(ctx, id)
	if u.SessionVersion != 2 || !u.CanManageUsers {
		t.Fatalf("after update = %+v", u)
	}
	if err := s.UpdateUserPermissions(ctx, "999999999999999999", true, true); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("update unknown = %v", err)
	}

	// A failing hook rolls the whole removal back.
	boom := errors.New("boom")
	s.OnUserRemoved(func(context.Context, pgx.Tx, string) error { return boom })
	if err := s.RemoveUser(ctx, id); !errors.Is(err, boom) {
		t.Fatalf("remove = %v", err)
	}
	if _, found, _ := s.GetUser(ctx, id); !found {
		t.Fatal("failed removal must not delete the user")
	}
	s.hooks.hooks = nil

	var hooked string
	s.OnUserRemoved(func(_ context.Context, tx pgx.Tx, uid string) error {
		hooked = uid
		var n int
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM app_user_readd_required WHERE user_id = $1`, uid).Scan(&n)
	})
	if err := s.RemoveUser(ctx, id); err != nil || hooked != id {
		t.Fatalf("remove = %v, hooked %q", err, hooked)
	}
	// Re-add resumes above the removed version (2 + 1 bump = 3, so 4).
	u, err = s.AddUser(ctx, id, true, false)
	if err != nil || u.SessionVersion != 4 {
		t.Fatalf("re-add = %+v, %v", u, err)
	}
	var n int
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM app_user_readd_required`).Scan(&n)
	if n != 0 {
		t.Fatal("re-add must clear the marker")
	}
}

func TestTouchUnknownUserGrantsNothing(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	u, found, err := s.TouchUser(ctx, DiscordUser{ID: "123456789012345678", Username: "x"})
	if err != nil || found || u.CanLookup || u.Username != "x" {
		t.Fatalf("touch = %+v %v %v", u, found, err)
	}
	if users, _ := s.ListUsers(ctx); len(users) != 0 {
		t.Fatal("touch must not create a row")
	}
}

func TestPatchUserPermissionsKeepsUnsetFields(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	const id = "123456789012345678"
	if _, err := s.AddUser(ctx, id, true, false); err != nil {
		t.Fatal(err)
	}
	yes := true
	u, err := s.PatchUserPermissions(ctx, id, PermissionPatch{ManageUsers: &yes})
	if err != nil || !u.CanLookup || !u.CanManageUsers || u.SessionVersion != 2 {
		t.Fatalf("patch = %+v, %v", u, err)
	}
	if _, err := s.PatchUserPermissions(ctx, "999999999999999999", PermissionPatch{Lookup: &yes}); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("patch unknown = %v", err)
	}
}

func TestReadAPIPermission(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	const id = "123456789012345678"
	u, err := s.AddUser(ctx, id, true, false)
	if err != nil || u.CanReadAPI {
		t.Fatalf("add = %+v, %v", u, err)
	}
	yes := true
	got, err := s.PatchUserPermissions(ctx, id, PermissionPatch{ReadAPI: &yes})
	if err != nil || !got.CanReadAPI || !got.CanLookup || got.CanManageUsers || got.SessionVersion != u.SessionVersion+1 {
		t.Fatalf("patch = %+v, %v", got, err)
	}
	// A patch of another permission leaves it alone.
	if got, err = s.PatchUserPermissions(ctx, id, PermissionPatch{ManageUsers: &yes}); err != nil || !got.CanReadAPI || !got.CanManageUsers {
		t.Fatalf("patch another = %+v, %v", got, err)
	}
	if u, err = s.AddUser(ctx, id, true, false); err != nil || u.CanReadAPI {
		t.Fatalf("add again = %+v, %v", u, err)
	}
}

func TestEnsureUserCreatesPermissionlessRow(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	const id = "123456789012345678"
	for i := 0; i < 2; i++ {
		if err := s.EnsureUser(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	u, found, _ := s.GetUser(ctx, id)
	if !found || u.CanLookup || u.CanManageUsers || u.SessionVersion != 1 {
		t.Fatalf("ensure = %+v found=%v", u, found)
	}
	if _, err := s.AddUser(ctx, id, true, false); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureUser(ctx, id); err != nil {
		t.Fatal(err)
	}
	if u, _, _ := s.GetUser(ctx, id); !u.CanLookup {
		t.Fatal("ensure must not reset existing permissions")
	}
}
