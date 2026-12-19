CREATE TABLE node_commands (
    id INTEGER PRIMARY KEY,
    node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    command TEXT NOT NULL,
    receipt TEXT NOT NULL UNIQUE,
    UNIQUE (node_id, command)
);
