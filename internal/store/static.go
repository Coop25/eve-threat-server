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
}

// StaticNeighbour is a directed stargate link between two systems.
type StaticNeighbour struct{ From, To int32 }

// StaticType is one inventory type with its group and category.
type StaticType struct {
	ID         int32
	Name       string
	GroupID    int32
	CategoryID int32
}

const staticBuildKey = "build"

// StaticBuild returns the build identifier of the stored static data, or ""
// when none has been loaded.
func (s *Store) StaticBuild(ctx context.Context) (string, error) {
	var v string
	err := s.pool.QueryRow(ctx, `SELECT value FROM static_meta WHERE key=$1`, staticBuildKey).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read static build: %w", err)
	}
	return v, nil
}

// ReplaceStatic replaces the systems, system_neighbours and ship_types tables
// and the stored build in one transaction.
func (s *Store) ReplaceStatic(ctx context.Context, build string, systems []StaticSystem, neighbours []StaticNeighbour, types []StaticType) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `TRUNCATE systems, system_neighbours, ship_types`); err != nil {
		return fmt.Errorf("truncate static: %w", err)
	}
	sysRows := make([][]any, len(systems))
	for i, x := range systems {
		sysRows[i] = []any{x.ID, x.Name, x.Security, x.ConstellationID, x.RegionID}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"systems"},
		[]string{"system_id", "name", "security", "constellation_id", "region_id"}, pgx.CopyFromRows(sysRows)); err != nil {
		return fmt.Errorf("copy systems: %w", err)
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
		typeRows[i] = []any{t.ID, t.Name, t.GroupID, t.CategoryID}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"ship_types"},
		[]string{"type_id", "name", "group_id", "category_id"}, pgx.CopyFromRows(typeRows)); err != nil {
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
	rows, err = s.pool.Query(ctx, `SELECT type_id, name, group_id, category_id FROM ship_types`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("query types: %w", err)
	}
	for rows.Next() {
		var t StaticType
		if err := rows.Scan(&t.ID, &t.Name, &t.GroupID, &t.CategoryID); err != nil {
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
