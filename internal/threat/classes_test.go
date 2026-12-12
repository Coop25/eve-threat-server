package threat

import "testing"

func TestSecurityClass(t *testing.T) {
	cases := []struct {
		sec  float64
		id   int32
		want Space
	}{
		{0.45, 30000001, Highsec},
		{0.44, 30000001, Lowsec},
		{0.05, 30000001, Lowsec},
		{0.04, 30000001, Nullsec},
		{-0.3, 30000001, Nullsec},
		{0, 31000001, Wormhole},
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
