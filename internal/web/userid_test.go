package web

import "testing"

func TestNormalizeUserID(t *testing.T) {
	tests := []struct {
		in, want string
		ok       bool
	}{
		{"200000000000000002", "200000000000000002", true},
		{"2117654321", "eve:2117654321", true},
		{"eve:90000001", "eve:90000001", true},
		{"", "", false},
		{"123", "", false},
		{"1234567890123456", "", false},
		{" 2117654321", "", false},
		{"2117654321 ", "", false},
		{"02117654321", "", false},
		{"eve:0123456789", "", false},
		{"eve:2147483648", "", false},
		{"eve:", "", false},
		{"EVE:2117654321", "", false},
		{"eve:12a45678", "", false},
		{"../etc/passwd", "", false},
	}
	for _, tc := range tests {
		got, ok := normalizeUserID(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("normalizeUserID(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestValidUserIDCanonicalOnly(t *testing.T) {
	if validUserID("2117654321") {
		t.Error("bare EVE ID must not be canonical")
	}
	if !validUserID("eve:2117654321") {
		t.Error("eve:<n> must be valid")
	}
	if !validUserID("200000000000000002") {
		t.Error("snowflake must be valid")
	}
}

func TestUserProvider(t *testing.T) {
	if got := userProvider("eve:12345678"); got != "eve" {
		t.Errorf("got %q", got)
	}
	if got := userProvider("200000000000000002"); got != "discord" {
		t.Errorf("got %q", got)
	}
}

func TestEveCharacterID(t *testing.T) {
	if n, ok := eveCharacterID("eve:2117654321"); !ok || n != 2117654321 {
		t.Errorf("got %d, %v", n, ok)
	}
	if _, ok := eveCharacterID("2117654321"); ok {
		t.Error("bare ID must fail")
	}
}
