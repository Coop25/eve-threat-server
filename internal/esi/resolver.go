package esi

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

const affiliationTTL = time.Hour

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

// Resolve returns the characters found (in input order, one per distinct name)
// and the names that could not be resolved. ESI failures are logged and leave
// the affected names unresolved (or served from stale cache); err is non-nil
// only for database failures.
func (r *Resolver) Resolve(ctx context.Context, names []string) (found []store.Character, unresolved []string, err error) {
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
	newIDs := map[string]int64{}
	if len(misses) > 0 {
		ids, err := r.c.ResolveNames(ctx, misses)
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
	for _, id := range newIDs {
		toCheck = append(toCheck, id)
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
		id, ok := newIDs[strings.ToLower(n)]
		if !ok {
			continue
		}
		aff, ok := affs[id]
		if !ok {
			continue // no affiliation yet: not usable, stays unresolved
		}
		toSave = append(toSave, store.Character{ID: id, Name: n, CorporationID: aff.CorporationID, AllianceID: aff.AllianceID, AffiliationCheckedAt: now})
	}
	for k, c := range have {
		if aff, ok := affs[c.ID]; ok {
			c.CorporationID, c.AllianceID, c.AffiliationCheckedAt = aff.CorporationID, aff.AllianceID, now
			have[k] = c
			toSave = append(toSave, c)
		}
	}

	// Names: canonical spelling of new characters plus unknown corp/alliance names.
	newChar := map[int64]bool{}
	for _, c := range toSave {
		if _, wasCached := cached[strings.ToLower(c.Name)]; !wasCached {
			newChar[c.ID] = true
		}
	}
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
	for id := range newChar {
		wantNames = append(wantNames, id)
	}
	if len(wantNames) > 0 {
		got, nerr := r.c.Names(ctx, wantNames)
		if nerr != nil {
			slog.Warn("esi: names failed", "err", nerr, "ids", len(wantNames))
		} else {
			ents := map[int64]string{}
			for id, name := range got {
				if !newChar[id] {
					ents[id] = name
				}
			}
			for i := range toSave {
				if name, ok := got[toSave[i].ID]; ok && newChar[toSave[i].ID] {
					toSave[i].Name = name
				}
			}
			if err := r.st.SaveEntityNames(ctx, ents); err != nil {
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
	// Index new characters by the input spelling too (canonical name may differ in case only).
	byID := map[int64]store.Character{}
	for _, c := range toSave {
		byID[c.ID] = c
	}
	for lower, id := range newIDs {
		if c, ok := byID[id]; ok {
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
