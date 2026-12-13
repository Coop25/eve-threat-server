package app

import (
	"context"
	"time"

	"github.com/Coop25/eve-threat-server/internal/scan"
)

// labelQualityEvery is how often the label match rates are recomputed.
const labelQualityEvery = 30 * time.Minute

// labelQualityWindow is the history the match rates are measured over.
const labelQualityWindow = 90 * 24 * time.Hour

// labelSource measures how often the archive label guesses match zKill.
type labelSource interface {
	LabelMatchRate(ctx context.Context, since time.Time) (ganked, padding float64, nGanked, nPadding int, err error)
}

// refreshLabelQuality measures the label match rates and hands them to set.
// On error set is not called, so the previous value stays in use.
func refreshLabelQuality(ctx context.Context, src labelSource, set func(scan.LabelQuality), now time.Time) error {
	g, p, ng, np, err := src.LabelMatchRate(ctx, now.Add(-labelQualityWindow))
	if err != nil {
		return err
	}
	set(scan.LabelQuality{GankedMatch: g, PaddingMatch: p, GankedSample: ng, PaddingSample: np})
	return nil
}
