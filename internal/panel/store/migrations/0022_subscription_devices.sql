ALTER TABLE sub_fetches ADD COLUMN client TEXT NOT NULL DEFAULT '';
CREATE TABLE subscription_devices (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 fingerprint TEXT NOT NULL,
 first_seen INTEGER NOT NULL,
 last_seen INTEGER NOT NULL,
 client TEXT NOT NULL,
 trusted INTEGER NOT NULL DEFAULT 0,
 UNIQUE(user_id, fingerprint)
);
CREATE INDEX subscription_devices_recent ON subscription_devices(user_id,last_seen);
CREATE TABLE device_limits (
 user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 soft_limit INTEGER NOT NULL CHECK(soft_limit BETWEEN 0 AND 64)
);
