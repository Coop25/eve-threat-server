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

// labelQualityTimeout bounds one measurement.
const labelQualityTimeout = 5 * time.Minute

// applyLabelQuality stores each measurement with set and calls rescore when
// set reports that the cards' warning started or stopped.
func applyLabelQuality(set func(scan.LabelQuality) bool, rescore func()) func(scan.LabelQuality) {
	return func(q scan.LabelQuality) {
		if set(q) {
			rescore()
		}
	}
}

// labelSource measures how often the archive label guesses match zKill.
type labelSource interface {
	LabelMatchRate(ctx context.Context, since time.Time) (ganked, padding float64, nGanked, nPadding int, err error)
}

// refreshLabelQuality measures the label match rates and hands them to set.
// On error set is not called, so the previous value stays in use.
func refreshLabelQuality(ctx context.Context, src labelSource, set func(scan.LabelQuality), now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, labelQualityTimeout)
	defer cancel()
	g, p, ng, np, err := src.LabelMatchRate(ctx, now.Add(-labelQualityWindow))
	if err != nil {
		return err
	}
	set(scan.LabelQuality{GankedMatch: g, PaddingMatch: p, GankedSample: ng, PaddingSample: np})
	return nil
}
