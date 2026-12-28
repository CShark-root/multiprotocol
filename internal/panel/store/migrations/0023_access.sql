CREATE TABLE access_groups (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 name TEXT NOT NULL UNIQUE COLLATE NOCASE
);
CREATE TABLE group_inbounds (
 group_id INTEGER NOT NULL REFERENCES access_groups(id) ON DELETE CASCADE,
 inbound_id INTEGER NOT NULL REFERENCES inbounds(id) ON DELETE CASCADE,
 PRIMARY KEY(group_id,inbound_id)
);
CREATE INDEX group_inbounds_by_inbound ON group_inbounds(inbound_id);
CREATE TABLE access_members (
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 group_id INTEGER NOT NULL REFERENCES access_groups(id) ON DELETE RESTRICT,
 PRIMARY KEY(user_id, group_id)
);
CREATE INDEX access_members_by_group ON access_members(group_id);
CREATE TABLE denied_inbounds (
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 inbound_id INTEGER NOT NULL REFERENCES inbounds(id) ON DELETE CASCADE,
 PRIMARY KEY(user_id,inbound_id)
);
CREATE INDEX denied_by_inbound ON denied_inbounds(inbound_id);
