// Package staticdata loads EVE Ref reference data and answers lookups on it.
package staticdata

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/ulikunitz/xz"
)

type refSystem struct {
	ID              int32                      `json:"solar_system_id"`
	Name            map[string]string          `json:"name"`
	Security        *float64                   `json:"security_status"`
	ConstellationID int32                      `json:"constellation_id"`
	RegionID        int32                      `json:"region_id"`
	Stargates       []int32                    `json:"stargates_to_system_ids"`
	Position2D      *struct{ X, Y float64 }    `json:"position2_d"`
	Position        *struct{ X, Y, Z float64 } `json:"position"`
	WormholeClass   int16                      `json:"wormhole_class_id"`
}

type refRegion struct {
	ID            int32             `json:"region_id"`
	Name          map[string]string `json:"name"`
	WormholeClass int16             `json:"wormhole_class_id"`
}

type refType struct {
	ID      int32             `json:"type_id"`
	Name    map[string]string `json:"name"`
	GroupID int32             `json:"group_id"`
}

type refGroup struct {
	ID         int32             `json:"group_id"`
	CategoryID int32             `json:"category_id"`
	Name       map[string]string `json:"name"`
}

type refMeta struct {
	BuildTime string `json:"build_time"`
	SDE       struct {
		Version int64 `json:"version"`
	} `json:"sde"`
}

// build is the identifier compared against the stored one: the SDE version
// from meta.json, falling back to its build_time.
func (m refMeta) build() string {
	if m.SDE.Version != 0 {
		return strconv.FormatInt(m.SDE.Version, 10)
	}
	return m.BuildTime
}

// Load downloads the EVE Ref reference-data tar.xz from url and replaces the
// static tables in one transaction. It does nothing when meta.json's build
// matches the stored build.
func Load(ctx context.Context, httpClient *http.Client, url string, st *store.Store) error {
	stored, err := st.StaticBuild(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("download static data: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download static data: status %d", resp.StatusCode)
	}
	xr, err := xz.NewReader(resp.Body)
	if err != nil {
		return fmt.Errorf("open xz: %w", err)
	}

	var (
		meta     *refMeta
		systems  []store.StaticSystem
		regions  []store.StaticRegion
		nbs      []store.StaticNeighbour
		types    []refType
		catByGrp = map[int32]int32{}
		grpName  = map[int32]string{}
		seen     = map[string]bool{}
	)
	tr := tar.NewReader(xr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		switch path.Base(hdr.Name) {
		case "meta.json", "solar_systems.json", "types.json", "groups.json", "regions.json":
			if seen[path.Base(hdr.Name)] {
				return fmt.Errorf("static data archive has more than one %s", path.Base(hdr.Name))
			}
			seen[path.Base(hdr.Name)] = true
		}
		switch path.Base(hdr.Name) {
		case "meta.json":
			var m refMeta
			if err := json.NewDecoder(tr).Decode(&m); err != nil {
				return fmt.Errorf("decode meta.json: %w", err)
			}
			if m.build() == "" {
				return errors.New("meta.json carries no build identifier")
			}
			if m.build() == stored {
				return nil
			}
			meta = &m
		case "solar_systems.json":
			err = streamEntries(tr, func(key string, raw json.RawMessage) error {
				var s refSystem
				if err := json.Unmarshal(raw, &s); err != nil {
					return err
				}
				if s.ID == 0 {
					id, ok := keyID(key)
					if !ok {
						return nil
					}
					s.ID = id
				}
				if s.Security == nil {
					return fmt.Errorf("system %d has no security_status", s.ID)
				}
				if s.Name["en"] == "" {
					return fmt.Errorf("system %d has no name.en", s.ID)
				}
				sys := store.StaticSystem{ID: s.ID, Name: s.Name["en"],
					Security: *s.Security, ConstellationID: s.ConstellationID, RegionID: s.RegionID,
					WormholeClass: s.WormholeClass}
				if s.Position2D != nil {
					sys.X, sys.Y = &s.Position2D.X, &s.Position2D.Y
				} else if s.Position != nil && s.ID >= 31000000 && s.ID <= 31999999 {
					// J-space has no 2D map position: keep its 3D one seen
					// from above (x, -z), which the map uses only for each
					// region's shape inside its wormhole cloud.
					x, y := s.Position.X, -s.Position.Z
					sys.X, sys.Y = &x, &y
				}
				systems = append(systems, sys)
				for _, to := range s.Stargates {
					nbs = append(nbs, store.StaticNeighbour{From: s.ID, To: to})
				}
				return nil
			})
		case "regions.json":
			err = streamEntries(tr, func(key string, raw json.RawMessage) error {
				var r refRegion
				if err := json.Unmarshal(raw, &r); err != nil {
					return err
				}
				if r.ID == 0 {
					id, ok := keyID(key)
					if !ok {
						return nil
					}
					r.ID = id
				}
				if r.Name["en"] == "" {
					return nil
				}
				regions = append(regions, store.StaticRegion{ID: r.ID, Name: r.Name["en"], WormholeClass: r.WormholeClass})
				return nil
			})
		case "types.json":
			err = streamEntries(tr, func(key string, raw json.RawMessage) error {
				var t refType
				if err := json.Unmarshal(raw, &t); err != nil {
					return err
				}
				if t.ID == 0 {
					id, ok := keyID(key)
					if !ok {
						return nil
					}
					t.ID = id
				}
				types = append(types, t)
				return nil
			})
		case "groups.json":
			err = streamEntries(tr, func(key string, raw json.RawMessage) error {
				var g refGroup
				if err := json.Unmarshal(raw, &g); err != nil {
					return err
				}
				if g.ID == 0 {
					id, ok := keyID(key)
					if !ok {
						return nil
					}
					g.ID = id
				}
				catByGrp[g.ID] = g.CategoryID
				grpName[g.ID] = g.Name["en"]
				return nil
			})
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", hdr.Name, err)
		}
	}
	if meta == nil || !seen["solar_systems.json"] || !seen["types.json"] || !seen["groups.json"] {
		return errors.New("static data archive is missing meta.json, solar_systems.json, types.json or groups.json")
	}
	if len(systems) == 0 || len(types) == 0 || len(catByGrp) == 0 {
		return errors.New("static data archive has no systems, types or groups")
	}
	if len(nbs) == 0 {
		return errors.New("static data archive has no stargate links")
	}
	out := make([]store.StaticType, 0, len(types))
	for _, t := range types {
		cat, ok := catByGrp[t.GroupID]
		if !ok || t.Name["en"] == "" {
			continue
		}
		out = append(out, store.StaticType{ID: t.ID, Name: t.Name["en"], GroupID: t.GroupID, CategoryID: cat, GroupName: grpName[t.GroupID]})
	}
	if dropped := len(types) - len(out); len(out) == 0 || dropped*10 > len(types) {
		return fmt.Errorf("static data archive: %d of %d types have no group or name", dropped, len(types))
	}
	return st.ReplaceStatic(ctx, meta.build(), systems, regions, nbs, out)
}

func keyID(key string) (int32, bool) {
	n, err := strconv.ParseInt(key, 10, 32)
	return int32(n), err == nil
}

// streamEntries walks a top-level JSON object (keyed by ID) or array and calls
// fn for each element. Array elements get an empty key.
func streamEntries(r io.Reader, fn func(key string, raw json.RawMessage) error) error {
	dec := json.NewDecoder(r)
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return err
			}
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return err
			}
			if err := fn(kt.(string), raw); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for dec.More() {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return err
			}
			if err := fn("", bytes.TrimSpace(raw)); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unexpected top-level JSON token %v", tok)
	}
	return nil
}

// UserAgent is sent on EVE Ref requests.
var UserAgent = "eve-threat-server/dev (+https://github.com/Coop25/eve-threat-server)"
