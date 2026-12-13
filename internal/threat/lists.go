package threat

// Standing is a list entry's kind: blue (friendly) or watched.
type Standing string

const (
	// StandingBlue is a friendly: scored, but Low, out of the group signal
	// and never driving the verdict.
	StandingBlue Standing = "blue"
	// StandingWatch is a known threat: raised to at least the entry's level.
	StandingWatch Standing = "watch"
)

// Mark is the list entry that applies to a capsuleer.
type Mark struct {
	Standing Standing `json:"standing"`
	// Level is the least level of a watched capsuleer (LevelHigh or
	// LevelCaution); empty for blue.
	Level Level  `json:"level,omitempty"`
	Note  string `json:"note,omitempty"`
	// Scope is "server" or "personal".
	Scope string `json:"scope"`
	// Kind is the entry that matched: "character", "corporation" or
	// "alliance".
	Kind string `json:"kind"`
}

// Lists are a viewer's blue and watch entries by ID. A Lists is never
// changed after it is built: Settings carry it by pointer, and the live hub
// shares one scoring between viewers with the same pointer.
type Lists struct {
	Characters, Corporations, Alliances map[int64]Mark
}

// MarkFor returns the entry that applies to p among the capsuleer's, their
// corporation's and their alliance's. Blue wins over watched, but a
// personal entry never overrides the server list, so the order is: server
// blue, server watch, personal blue, personal watch (a personal blue on an
// alliance cannot hide a capsuleer the server watches). Within a rank the
// most specific entry is reported; a watch applies at the highest level
// among the matching watch entries. A nil Lists matches nothing.
func (l *Lists) MarkFor(p PilotInput) (Mark, bool) {
	if l == nil {
		return Mark{}, false
	}
	var matches []Mark
	add := func(m map[int64]Mark, id int64) {
		if id == 0 {
			return
		}
		if mk, ok := m[id]; ok {
			matches = append(matches, mk)
		}
	}
	add(l.Characters, p.CharacterID)
	add(l.Corporations, p.CorporationID)
	add(l.Alliances, p.AllianceID)
	if len(matches) == 0 {
		return Mark{}, false
	}
	out := matches[0]
	for _, m := range matches[1:] {
		if markRank(m) > markRank(out) {
			out = m
		}
	}
	if out.Standing == StandingWatch {
		for _, m := range matches {
			if m.Standing == StandingWatch && scoreBands[m.Level][0] > scoreBands[out.Level][0] {
				out.Level = m.Level
			}
		}
	}
	return out, true
}

// markRank orders entries for MarkFor: server blue, server watch, personal
// blue, personal watch.
func markRank(m Mark) int {
	r := 0
	if m.Standing == StandingBlue {
		r = 1
	}
	if m.Scope == "server" {
		r += 2
	}
	return r
}

// markReason is the reason a list entry puts first.
func markReason(m Mark) string {
	switch {
	case m.Standing == StandingBlue && m.Note != "":
		return "Blue: " + m.Note
	case m.Standing == StandingBlue:
		return "Marked blue"
	case m.Note != "":
		return "Watchlist: " + m.Note
	}
	return "On the watchlist"
}

// marksFor looks every resolved pilot up in the lists; nil when there are
// none.
func marksFor(pilots []PilotInput, l *Lists) []*Mark {
	if l == nil {
		return nil
	}
	out := make([]*Mark, len(pilots))
	for i, p := range pilots {
		if !p.Resolved {
			continue
		}
		if m, ok := l.MarkFor(p); ok {
			out[i] = &m
		}
	}
	return out
}

func isBlue(m *Mark) bool { return m != nil && m.Standing == StandingBlue }
