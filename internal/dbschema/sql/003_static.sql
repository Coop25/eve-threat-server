CREATE TABLE IF NOT EXISTS static_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS systems (
    system_id        INTEGER PRIMARY KEY,
    name             TEXT NOT NULL,
    security         DOUBLE PRECISION NOT NULL,
    constellation_id INTEGER NOT NULL DEFAULT 0,
    region_id        INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS system_neighbours (
    system_id    INTEGER NOT NULL,
    neighbour_id INTEGER NOT NULL,
    PRIMARY KEY (system_id, neighbour_id)
);

CREATE TABLE IF NOT EXISTS ship_types (
    type_id     INTEGER PRIMARY KEY,
    name        TEXT NOT NULL,
    group_id    INTEGER NOT NULL,
    category_id INTEGER NOT NULL
);
