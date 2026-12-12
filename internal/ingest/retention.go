package ingest

import (
	"context"
	"time"
)

// retentionGrace keeps kills a week past the window so scoring never reads a
// half-expired history.
const retentionGrace = 7 * 24 * time.Hour

// RetentionStore is the part of the store retention uses.
type RetentionStore interface {
	DeleteKillsBefore(ctx context.Context, t time.Time) (int64, error)
}

// RunRetention deletes killmails older than now - retentionDays - 7 days and
// returns how many were removed.
func RunRetention(ctx context.Context, st RetentionStore, retentionDays int, now time.Time) (int64, error) {
	cutoff := now.AddDate(0, 0, -retentionDays).Add(-retentionGrace)
	return st.DeleteKillsBefore(ctx, cutoff)
}
