package threat

import "testing"

func TestSystemKillCategory(t *testing.T) {
	const (
		frigate, destroyer, barge, freighter = 25, DestroyerGroupForTest, 463, 513
		catalyst                             = 16240
	)
	ship := func(group int32, attackers int) SystemKill {
		return SystemKill{Space: Lowsec, AttackerCount: attackers,
			VictimShipType: 587, VictimShipGroup: group, VictimCategory: ShipCategory}
	}
	with := func(k SystemKill, f func(*SystemKill)) SystemKill { f(&k); return k }
	ganked := func(k *SystemKill) { k.Ganked = true }
	hunter := func(k *SystemKill) { k.HunterHull = true }
	highsecCatalyst := func(k *SystemKill) { k.Space, k.VictimShipType, k.HunterHull = Highsec, catalyst, true }
	unknown := func(k *SystemKill) { k.VictimShipGroup, k.VictimCategory, k.Ganked = 0, 0, true }

	for _, c := range []struct {
		name string
		kill SystemKill
		want string
	}{
		{"structure killed by 60", with(ship(1657, 60), func(k *SystemKill) { k.VictimCategory, k.Ganked = StructureCategory, true }), "structure"},
		{"customs office killed by 60", with(ship(1025, 60), func(k *SystemKill) { k.VictimCategory = OrbitalCategory }), "structure"},
		{"starbase", with(ship(365, 5), func(k *SystemKill) { k.VictimCategory, k.HunterHull = StarbaseCategory, true }), "structure"},
		{"sovereignty structure", with(ship(1012, 5), func(k *SystemKill) { k.VictimCategory = SovereigntyCategory }), "structure"},
		{"ganked freighter", with(ship(freighter, 60), ganked), "gank"},
		{"barge killed by 60", ship(barge, 60), "fleet"},
		{"50 attackers", ship(frigate, 50), "fleet"},
		{"49 attackers", ship(frigate, 49), "other"},
		{"highsec Catalyst victim, hunter attacker", with(ship(destroyer, 1), highsecCatalyst), "other"},
		{"lowsec Catalyst victim, hunter attacker", with(ship(destroyer, 1), func(k *SystemKill) { k.VictimShipType, k.HunterHull = catalyst, true }), "hunter"},
		{"barge by 9", with(ship(barge, 9), hunter), "pve_victim"},
		{"barge by 10", ship(barge, 10), "other"},
		{"barge by 10 with a hunter", with(ship(barge, 10), hunter), "hunter"},
		{"combat ship by a hunter hull", with(ship(frigate, 2), hunter), "hunter"},
		{"combat ship", ship(frigate, 2), "other"},
		{"unknown victim, even when ganked", with(ship(barge, 60), unknown), "unclassified"},
	} {
		if got := SystemKillCategory(c.kill); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
