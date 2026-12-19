-- Delayed traffic, bot buttons and routing rules can refer to deleted rows.
CREATE TABLE deleted_ids (entity TEXT PRIMARY KEY, highest INTEGER NOT NULL);
INSERT INTO deleted_ids VALUES ('users', 0), ('nodes', 0), ('inbounds', 0);

CREATE TRIGGER remember_users_id AFTER DELETE ON users BEGIN
    UPDATE deleted_ids SET highest = max(highest, OLD.id) WHERE entity = 'users';
END;

CREATE TRIGGER remember_nodes_id AFTER DELETE ON nodes BEGIN
    UPDATE deleted_ids SET highest = max(highest, OLD.id) WHERE entity = 'nodes';
END;

CREATE TRIGGER remember_inbounds_id AFTER DELETE ON inbounds BEGIN
    UPDATE deleted_ids SET highest = max(highest, OLD.id) WHERE entity = 'inbounds';
END;
