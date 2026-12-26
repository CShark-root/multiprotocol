-- One sample per minute and server. ID 0 is the panel host.
CREATE TABLE server_history (
    node_id INTEGER NOT NULL,
    minute INTEGER NOT NULL,
    load_pct REAL,
    mem_pct REAL,
    disk_pct REAL,
    rx REAL,
    tx REAL,
    uptime INTEGER,
    restarted INTEGER NOT NULL,
    PRIMARY KEY (node_id, minute)
) WITHOUT ROWID;
CREATE INDEX server_history_retention ON server_history (minute);
CREATE TRIGGER forget_server_history AFTER DELETE ON nodes BEGIN
    DELETE FROM server_history WHERE node_id = OLD.id;
END;
