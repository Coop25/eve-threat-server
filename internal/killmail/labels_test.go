package killmail

import (
	"slices"
	"testing"
	"time"
)

func TestMarkArchiveGanks(t *testing.T) {
	t0 := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	mk := func(id int64, labels ...string) Killmail {
		return Killmail{ID: id, Time: t0, Labels: labels, Attackers: []Attacker{{CharacterID: 7}}}
	}
	cases := []struct {
		name    string
		labels  string
		concord map[int64][]time.Time
		want    bool
	}{
		{"2m later", "loc:highsec", map[int64][]time.Time{7: {t0.Add(2 * time.Minute)}}, true},
		{"exactly 10m", "loc:highsec", map[int64][]time.Time{7: {t0.Add(10 * time.Minute)}}, true},
		{"15m later", "loc:highsec", map[int64][]time.Time{7: {t0.Add(15 * time.Minute)}}, false},
		{"before the kill", "loc:highsec", map[int64][]time.Time{7: {t0.Add(-time.Minute)}}, false},
		{"lowsec", "loc:lowsec", map[int64][]time.Time{7: {t0.Add(2 * time.Minute)}}, false},
		{"other pilot", "loc:highsec", map[int64][]time.Time{8: {t0.Add(2 * time.Minute)}}, false},
		{"second time in window", "loc:highsec", map[int64][]time.Time{7: {t0.Add(-time.Hour), t0.Add(time.Minute)}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			day := []Killmail{mk(1, c.labels)}
			MarkArchiveGanks(day, c.concord)
			if got := slices.Contains(day[0].Labels, "ganked"); got != c.want {
				t.Fatalf("ganked = %v, want %v (labels %v)", got, c.want, day[0].Labels)
			}
		})
	}
}

func TestMarkArchiveGanksIdempotent(t *testing.T) {
	t0 := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	day := []Killmail{{Time: t0, Labels: []string{"loc:highsec"}, Attackers: []Attacker{{CharacterID: 7}}}}
	c := map[int64][]time.Time{7: {t0.Add(time.Minute)}}
	MarkArchiveGanks(day, c)
	MarkArchiveGanks(day, c)
	if n := len(day[0].Labels); n != 2 {
		t.Fatalf("labels = %v", day[0].Labels)
	}
}
