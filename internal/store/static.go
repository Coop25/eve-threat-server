package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// StaticSystem is one solar system row.
type StaticSystem struct {
	ID              int32
	Name            string
	Security        float64
	ConstellationID int32
	RegionID        int32
	// X and Y are the EVE Ref 2D map position; nil when the archive has none.
	X, Y *float64
	// WormholeClass is the system's own wormhole class; 0 for none (the
	// region's then applies).
	WormholeClass int16
}

// StaticRegion is one region id and its English name.
type StaticRegion struct {
	ID   int32
	Name string
	// WormholeClass is the region's wormhole class; 0 for none.
	WormholeClass int16
}

// MapSystem is a galaxy-map system: a positioned, gated k-space system, or
// a wormhole system with a class (no position: the page lays those out).
type MapSystem struct {
	ID       int32
	Name     string
	Security float64
	RegionID int32
	X, Y     float64
	// Class is the wormhole class; 0 for k-space.
	Class int16
}

// StaticNeighbour is a directed stargate link between two systems.
type StaticNeighbour struct{ From, To int32 }

// StaticType is one inventory type with its group and category.
type StaticType struct {
	ID         int32
	Name       string
	GroupID    int32
	CategoryID int32
	// GroupName is the English name of the type's group ("Assault
	// Frigate"); "" until static data with group names has loaded.
	GroupName string
}

const staticBuildKey = "build"

// StaticBuild returns the build identifier of the stored static data, or ""
// when none has been loaded.
func (s *Store) StaticBuild(ctx context.Context) (string, error) {
	return staticBuild(ctx, s.pool)
}

// staticBuild is StaticBuild on the pool or inside a transaction.
func staticBuild(ctx context.Context, q querier) (string, error) {
	var v string
	err := q.QueryRow(ctx, `SELECT value FROM static_meta WHERE key=$1`, staticBuildKey).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read static build: %w", err)
	}
	return v, nil
}

// ReplaceStatic replaces the systems, regions, system_neighbours and ship_types
// tables and the stored build in one transaction.
func (s *Store) ReplaceStatic(ctx context.Context, build string, systems []StaticSystem, regions []StaticRegion, neighbours []StaticNeighbour, types []StaticType) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `TRUNCATE systems, regions, system_neighbours, ship_types`); err != nil {
		return fmt.Errorf("truncate static: %w", err)
	}
	sysRows := make([][]any, len(systems))
	for i, x := range systems {
		sysRows[i] = []any{x.ID, x.Name, x.Security, x.ConstellationID, x.RegionID, x.X, x.Y, nullClass(x.WormholeClass)}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"systems"},
		[]string{"system_id", "name", "security", "constellation_id", "region_id", "x", "y", "wormhole_class"}, pgx.CopyFromRows(sysRows)); err != nil {
		return fmt.Errorf("copy systems: %w", err)
	}
	regionRows := make([][]any, len(regions))
	for i, r := range regions {
		regionRows[i] = []any{r.ID, r.Name, nullClass(r.WormholeClass)}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"regions"},
		[]string{"region_id", "name", "wormhole_class"}, pgx.CopyFromRows(regionRows)); err != nil {
		return fmt.Errorf("copy regions: %w", err)
	}
	nbRows := make([][]any, len(neighbours))
	for i, n := range neighbours {
		nbRows[i] = []any{n.From, n.To}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"system_neighbours"},
		[]string{"system_id", "neighbour_id"}, pgx.CopyFromRows(nbRows)); err != nil {
		return fmt.Errorf("copy neighbours: %w", err)
	}
	typeRows := make([][]any, len(types))
	for i, t := range types {
		typeRows[i] = []any{t.ID, t.Name, t.GroupID, t.CategoryID, t.GroupName}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"ship_types"},
		[]string{"type_id", "name", "group_id", "category_id", "group_name"}, pgx.CopyFromRows(typeRows)); err != nil {
		return fmt.Errorf("copy types: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO static_meta (key, value) VALUES ($1,$2)
        ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, staticBuildKey, build); err != nil {
		return fmt.Errorf("write build: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// nullClass stores a wormhole class of 0 (none) as NULL.
func nullClass(c int16) *int16 {
	if c == 0 {
		return nil
	}
	return &c
}

// whClassExpr is a system's effective wormhole class: its own, else its
// region's (systems s, regions r).
const whClassExpr = `COALESCE(s.wormhole_class, r.wormhole_class)`

// SystemWormholeClasses returns the effective wormhole class of every system
// that has one.
func (s *Store) SystemWormholeClasses(ctx context.Context) (map[int32]int16, error) {
	rows, err := s.pool.Query(ctx, `SELECT s.system_id, `+whClassExpr+` FROM systems s
		LEFT JOIN regions r ON r.region_id = s.region_id
		WHERE `+whClassExpr+` IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("query wormhole classes: %w", err)
	}
	defer rows.Close()
	out := map[int32]int16{}
	for rows.Next() {
		var id int32
		var c int16
		if err := rows.Scan(&id, &c); err != nil {
			return nil, fmt.Errorf("scan wormhole class: %w", err)
		}
		out[id] = c
	}
	return out, rows.Err()
}

// LoadStatic reads all static tables back.
func (s *Store) LoadStatic(ctx context.Context) ([]StaticSystem, []StaticNeighbour, []StaticType, error) {
	var systems []StaticSystem
	rows, err := s.pool.Query(ctx, `SELECT system_id, name, security, constellation_id, region_id FROM systems`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("query systems: %w", err)
	}
	for rows.Next() {
		var x StaticSystem
		if err := rows.Scan(&x.ID, &x.Name, &x.Security, &x.ConstellationID, &x.RegionID); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		systems = append(systems, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}

	var nbs []StaticNeighbour
	rows, err = s.pool.Query(ctx, `SELECT system_id, neighbour_id FROM system_neighbours`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("query neighbours: %w", err)
	}
	for rows.Next() {
		var n StaticNeighbour
		if err := rows.Scan(&n.From, &n.To); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		nbs = append(nbs, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}

	var types []StaticType
	rows, err = s.pool.Query(ctx, `SELECT type_id, name, group_id, category_id, group_name FROM ship_types`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("query types: %w", err)
	}
	for rows.Next() {
		var t StaticType
		if err := rows.Scan(&t.ID, &t.Name, &t.GroupID, &t.CategoryID, &t.GroupName); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		types = append(types, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	return systems, nbs, types, nil
}

// RegionNames returns every region's name by ID.
func (s *Store) RegionNames(ctx context.Context) (map[int32]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT region_id, name FROM regions`)
	if err != nil {
		return nil, fmt.Errorf("query regions: %w", err)
	}
	defer rows.Close()
	out := map[int32]string{}
	for rows.Next() {
		var id int32
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("scan region: %w", err)
		}
		out[id] = name
	}
	return out, rows.Err()
}

// MapData returns the galaxy-map systems (positioned k-space systems with at
// least one stargate, then wormhole systems with a class and their position
// seen from above, or 0, 0 when unknown), all regions, and
// the stargate links between the returned systems as unordered pairs (lower
// id first, each pair once).
func (s *Store) MapData(ctx context.Context) ([]MapSystem, []StaticRegion, [][2]int32, error) {
	rows, err := s.pool.Query(ctx, `SELECT system_id, name, security, region_id, x, y, 0::smallint FROM systems
		WHERE x IS NOT NULL AND y IS NOT NULL AND system_id < 31000000
		AND EXISTS (SELECT 1 FROM system_neighbours n WHERE n.system_id = systems.system_id)
		UNION ALL
		SELECT s.system_id, s.name, s.security, s.region_id, COALESCE(s.x, 0), COALESCE(s.y, 0), `+whClassExpr+` FROM systems s
		LEFT JOIN regions r ON r.region_id = s.region_id
		WHERE s.system_id BETWEEN 31000000 AND 31999999 AND `+whClassExpr+` IS NOT NULL
		ORDER BY 1`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("query map systems: %w", err)
	}
	var systems []MapSystem
	for rows.Next() {
		var m MapSystem
		if err := rows.Scan(&m.ID, &m.Name, &m.Security, &m.RegionID, &m.X, &m.Y, &m.Class); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		systems = append(systems, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}

	rows, err = s.pool.Query(ctx, `SELECT region_id, name FROM regions ORDER BY region_id`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("query regions: %w", err)
	}
	var regions []StaticRegion
	for rows.Next() {
		var r StaticRegion
		if err := rows.Scan(&r.ID, &r.Name); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		regions = append(regions, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}

	rows, err = s.pool.Query(ctx, `SELECT DISTINCT n.system_id, n.neighbour_id FROM system_neighbours n
		JOIN systems a ON a.system_id = n.system_id AND a.x IS NOT NULL AND a.y IS NOT NULL AND a.system_id < 31000000
		JOIN systems b ON b.system_id = n.neighbour_id AND b.x IS NOT NULL AND b.y IS NOT NULL AND b.system_id < 31000000
		WHERE n.system_id < n.neighbour_id
		UNION
		SELECT n.neighbour_id, n.system_id FROM system_neighbours n
		JOIN systems a ON a.system_id = n.system_id AND a.x IS NOT NULL AND a.y IS NOT NULL AND a.system_id < 31000000
		JOIN systems b ON b.system_id = n.neighbour_id AND b.x IS NOT NULL AND b.y IS NOT NULL AND b.system_id < 31000000
		WHERE n.system_id > n.neighbour_id
		ORDER BY 1, 2`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("query map gates: %w", err)
	}
	var gates [][2]int32
	for rows.Next() {
		var g [2]int32
		if err := rows.Scan(&g[0], &g[1]); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		gates = append(gates, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	return systems, regions, gates, nil
}

// MapCoordsMissing reports whether systems are loaded but none has a 2D
// position yet (the first boot after the positions column was added).
func (s *Store) MapCoordsMissing(ctx context.Context) (bool, error) {
	var missing bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM systems)
		AND NOT EXISTS (SELECT 1 FROM systems WHERE x IS NOT NULL)`).Scan(&missing)
	if err != nil {
		return false, fmt.Errorf("check map coords: %w", err)
	}
	return missing, nil
}
