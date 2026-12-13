package scan

import (
	"fmt"
	"math"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

const (
	// LabelWarnBelow is the label match rate under which cards warn that
	// estimated labels may be wrong.
	LabelWarnBelow = 0.90
	// LabelWarnMinSample is how many measured kills a rate needs before it
	// can warn, so a fresh install does not warn on noise.
	LabelWarnMinSample = 200
)

// LabelQuality is how well the archive label estimates matched zKill's own
// labels on recent live kills (store.LabelMatchRate). The zero value means
// not measured yet: no warning.
type LabelQuality struct {
	GankedMatch, PaddingMatch   float64
	GankedSample, PaddingSample int
}

// GankedLow reports whether estimated "ganked" labels are too unreliable.
func (q LabelQuality) GankedLow() bool {
	return q.GankedSample >= LabelWarnMinSample && q.GankedMatch < LabelWarnBelow
}

// PaddingLow reports whether estimated "padding" labels are too unreliable.
func (q LabelQuality) PaddingLow() bool {
	return q.PaddingSample >= LabelWarnMinSample && q.PaddingMatch < LabelWarnBelow
}

// SetLabelQuality sets the label match rates cards warn from. It reports
// whether cards started or stopped warning, so the caller can re-score the
// cards already on screen.
func (s *Service) SetLabelQuality(q LabelQuality) (warnChanged bool) {
	var prev LabelQuality
	if old := s.labels.Swap(&q); old != nil {
		prev = *old
	}
	return prev.GankedLow() != q.GankedLow() || prev.PaddingLow() != q.PaddingLow()
}

// LabelQuality is the last measurement; the zero value when there is none.
func (s *Service) LabelQuality() LabelQuality {
	if q := s.labels.Load(); q != nil {
		return *q
	}
	return LabelQuality{}
}

// labelWarning is the card's note when estimated labels on its kills may be
// wrong, or "". Gank labels matter for highsec kills; padding labels only
// when the viewer leaves padding out. Each killmail counts once.
func labelWarning(q LabelQuality, aks []store.AttackerKill, spaceOf func(int32) threat.Space, includePadding bool) string {
	gank, pad := q.GankedLow(), q.PaddingLow() && !includePadding
	if !gank && !pad {
		return ""
	}
	seen := map[int64]bool{}
	var highsec, all int
	for _, ak := range aks {
		k := ak.Killmail
		if k.LabelSource != killmail.SourceArchive || seen[k.ID] {
			continue
		}
		seen[k.ID] = true
		all++
		if spaceOf(k.SystemID) == threat.Highsec {
			highsec++
		}
	}
	switch {
	case gank && highsec > 0:
		return fmt.Sprintf("Gank labels on %d older %s are estimated (%d%% accurate); ganks may be miscounted until zKill labels arrive.",
			highsec, killWord(highsec), pct(q.GankedMatch))
	case pad && all > 0:
		return fmt.Sprintf("Shuttle and rookie ship labels on %d older %s are estimated (%d%% accurate); some may be counted or left out wrongly until zKill labels arrive.",
			all, killWord(all), pct(q.PaddingMatch))
	}
	return ""
}

func killWord(n int) string {
	if n == 1 {
		return "kill"
	}
	return "kills"
}

func pct(f float64) int { return int(math.Round(f * 100)) }
