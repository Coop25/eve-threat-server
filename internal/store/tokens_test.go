package store

import (
	"context"
	"errors"
	"testing"
)

func TestCreateTokenRequiresUser(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, _, err := s.CreateToken(ctx, "999", "pc"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("CreateToken for unknown user = %v, want ErrUserNotFound", err)
	}
	// A removed user cannot mint a token either (the RemoveUser/CreateToken race).
	if _, err := s.AddUser(ctx, "42", true, false); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveUser(ctx, "42"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateToken(ctx, "42", "pc"); !errors.Is(err, ErrUserNotFound) {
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
	plain, _, err := s.CreateToken(ctx, "42", "pc")
	if err != nil {
		t.Fatal(err)
	}
	// Row gone without the removal hook having run: still 401, never 403.
	if _, err := s.pool.Exec(ctx, `DELETE FROM app_users WHERE user_id = '42'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.UserForToken(ctx, plain); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("UserForToken = %v, want ErrTokenInvalid", err)
	}
}
