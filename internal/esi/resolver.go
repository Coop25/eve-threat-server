package esi

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

// affiliationTTL is how long a character's corporation and alliance are
// trusted before ESI is asked again. Ingested killmails restart it (see
// store.UpsertKillmailsTx), so active characters rarely need the call.
const affiliationTTL = 24 * time.Hour

// Resolver resolves character names using the cache first and ESI for misses.
type Resolver struct {
	c   *Client
	st  *store.Store
	now func() time.Time
}

// NewResolver builds a Resolver. A nil now defaults to time.Now.
func NewResolver(c *Client, st *store.Store, now func() time.Time) *Resolver {
	if now == nil {
		now = time.Now
	}
	return &Resolver{c: c, st: st, now: now}
}

// Cached returns the characters the cache already knows (in input order, one
// per distinct name) and the names it does not, without calling ESI. Stale
// affiliations are used as they are.
func (r *Resolver) Cached(ctx context.Context, names []string) (found []store.Character, missing []string, err error) {
	lowers := make([]string, len(names))
	for i, n := range names {
		lowers[i] = strings.ToLower(n)
	}
	cached, err := r.st.CachedCharacters(ctx, lowers)
	if err != nil {
		return nil, nil, err
	}
	done := map[string]bool{}
	for i, n := range names {
		if done[lowers[i]] {
			continue
		}
		done[lowers[i]] = true
		if c, ok := cached[lowers[i]]; ok {
			found = append(found, c)
		} else {
			missing = append(missing, n)
		}
	}
	return found, missing, nil
}

// Resolve returns the characters found (in input order, one per distinct name)
// and the names that could not be resolved. ESI failures are logged and leave
// the affected names unresolved (or served from stale cache); err is non-nil
// only for database failures.
func (r *Resolver) Resolve(ctx context.Context, names []string) (found []store.Character, unresolved []string, err error) {
	return r.ResolveWithProgress(ctx, names, nil)
}

// ResolveWithProgress is Resolve that reports, after each /universe/ids/
// batch, how many of the names that needed ESI were checked so far out of
// how many needed it. Names the cache knows need no ESI lookup; when none
// do, onProgress is never called. A nil onProgress is allowed.
func (r *Resolver) ResolveWithProgress(ctx context.Context, names []string, onProgress func(done, total int)) (found []store.Character, unresolved []string, err error) {
	lowers := make([]string, len(names))
	for i, n := range names {
		lowers[i] = strings.ToLower(n)
	}
	cached, err := r.st.CachedCharacters(ctx, lowers)
	if err != nil {
		return nil, nil, err
	}
	have := make(map[string]store.Character, len(cached)) // by lower name
	for k, v := range cached {
		have[k] = v
	}

	// Misses: distinct, in input order.
	var misses []string
	seen := map[string]bool{}
	for i, n := range names {
		if _, ok := have[lowers[i]]; !ok && !seen[lowers[i]] {
			seen[lowers[i]] = true
			misses = append(misses, n)
		}
	}
	newIDs := map[string]idName{}
	if len(misses) > 0 {
		ids, err := r.c.resolveCharacters(ctx, misses, onProgress)
		if err != nil {
			slog.Warn("esi: resolve names failed", "err", err, "names", len(misses))
		} else {
			newIDs = ids
		}
	}

	// Characters whose affiliation is new or stale.
	now := r.now()
	var toCheck []int64
	for _, c := range have {
		if now.Sub(c.AffiliationCheckedAt) > affiliationTTL {
			toCheck = append(toCheck, c.ID)
		}
	}
	for _, n := range newIDs {
		toCheck = append(toCheck, n.ID)
	}
	var affs map[int64]Affiliation
	if len(toCheck) > 0 {
		affs, err = r.c.Affiliations(ctx, toCheck)
		if err != nil {
			slog.Warn("esi: affiliations failed", "err", err, "ids", len(toCheck))
			affs = nil
		}
	}

	var toSave []store.Character
	for _, n := range misses {
		nm, ok := newIDs[strings.ToLower(n)]
		if !ok {
			continue
		}
		id := nm.ID
		aff, ok := affs[id]
		if !ok {
			continue // no affiliation yet: not usable, stays unresolved
		}
		toSave = append(toSave, store.Character{ID: id, Name: nm.Name, CorporationID: aff.CorporationID, AllianceID: aff.AllianceID, AffiliationCheckedAt: now})
	}
	for k, c := range have {
		if aff, ok := affs[c.ID]; ok {
			c.CorporationID, c.AllianceID, c.AffiliationCheckedAt = aff.CorporationID, aff.AllianceID, now
			have[k] = c
			toSave = append(toSave, c)
		}
	}

	// Names of corporations and alliances not yet cached.
	var entityIDs []int64
	entSeen := map[int64]bool{}
	for _, c := range toSave {
		for _, id := range []int64{c.CorporationID, c.AllianceID} {
			if id != 0 && !entSeen[id] {
				entSeen[id] = true
				entityIDs = append(entityIDs, id)
			}
		}
	}
	known, err := r.st.EntityNames(ctx, entityIDs)
	if err != nil {
		return nil, nil, err
	}
	var wantNames []int64
	for _, id := range entityIDs {
		if _, ok := known[id]; !ok {
			wantNames = append(wantNames, id)
		}
	}
	if len(wantNames) > 0 {
		got, nerr := r.c.Names(ctx, wantNames)
		if nerr != nil {
			slog.Warn("esi: names failed", "err", nerr, "ids", len(wantNames))
		} else {
			if err := r.st.SaveEntityNames(ctx, got); err != nil {
				return nil, nil, err
			}
		}
	}
	if err := r.st.SaveCharacters(ctx, toSave); err != nil {
		return nil, nil, err
	}

	byLower := make(map[string]store.Character, len(have)+len(toSave))
	for k, c := range have {
		byLower[k] = c
	}
	for _, c := range toSave {
		byLower[strings.ToLower(c.Name)] = c
	}
	byID := map[int64]store.Character{}
	for _, c := range toSave {
		byID[c.ID] = c
	}
	for lower, n := range newIDs {
		if c, ok := byID[n.ID]; ok {
			byLower[lower] = c
		}
	}

	done := map[string]bool{}
	for i, n := range names {
		if done[lowers[i]] {
			continue
		}
		done[lowers[i]] = true
		if c, ok := byLower[lowers[i]]; ok {
			found = append(found, c)
		} else {
			unresolved = append(unresolved, n)
		}
	}
	return found, unresolved, nil
}
