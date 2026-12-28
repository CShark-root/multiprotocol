-- No plaintext access tokens. API tokens are independent of browser sessions.
CREATE TABLE integration_tokens (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    token_hash BLOB UNIQUE NOT NULL,
    name TEXT NOT NULL UNIQUE COLLATE NOCASE,
    scopes TEXT NOT NULL,
    expires_at INTEGER,
    cidr TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    last_used_at INTEGER
);
CREATE TABLE integration_usage (
    id INTEGER PRIMARY KEY,
    token_id INTEGER NOT NULL,
    ts INTEGER NOT NULL,
    ip TEXT NOT NULL,
    method TEXT NOT NULL,
    path TEXT NOT NULL,
    status INTEGER NOT NULL
);
CREATE TRIGGER integration_bound_usage AFTER INSERT ON integration_usage
BEGIN
    DELETE FROM integration_usage WHERE id <=
        (SELECT id FROM integration_usage ORDER BY id DESC LIMIT 1 OFFSET 500);
END;

-- The endpoint (which can include a private path) and signing key are encrypted together.
CREATE TABLE webhooks (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE COLLATE NOCASE,
    host TEXT NOT NULL,
    destination TEXT NOT NULL,
    events TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    last_attempt_at INTEGER,
    last_status INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE webhook_queue (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    webhook_id INTEGER NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
    delivery_id TEXT NOT NULL DEFAULT (lower(hex(randomblob(16)))),
    type TEXT NOT NULL,
    ts INTEGER NOT NULL DEFAULT (unixepoch()),
    user_id INTEGER,
    resource TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    due INTEGER NOT NULL DEFAULT (unixepoch())
);
CREATE INDEX webhook_queue_due ON webhook_queue(due,id);
CREATE INDEX webhook_queue_sender ON webhook_queue(webhook_id,id);
CREATE TRIGGER webhook_queue_cap AFTER INSERT ON webhook_queue
BEGIN
    DELETE FROM webhook_queue WHERE webhook_id = NEW.webhook_id AND id <=
        (SELECT id FROM webhook_queue WHERE webhook_id = NEW.webhook_id ORDER BY id DESC LIMIT 1 OFFSET 512);
END;

-- Queue the event in the same transaction as the change, including bulk and Telegram operations.
-- Only event names, numeric user IDs and core/node labels. Never serialize credentials or notes.
CREATE TRIGGER hook_created AFTER INSERT ON users
BEGIN
    INSERT INTO webhook_queue(webhook_id,type,user_id)
        SELECT id,'user.created',NEW.id FROM webhooks WHERE instr(events,',user.created,') > 0;
END;
CREATE TRIGGER hook_removed AFTER DELETE ON users
BEGIN
    INSERT INTO webhook_queue(webhook_id,type,user_id)
        SELECT id,'user.deleted',OLD.id FROM webhooks WHERE instr(events,',user.deleted,') > 0;
END;
CREATE TRIGGER hook_updated AFTER UPDATE OF name,note,enabled,traffic_limit,reset_period,expire_at,
    quota_action,throttled_speed_mbps,speed_limit_mbps,sub_hidden,last_reset_at ON users
BEGIN
    INSERT INTO webhook_queue(webhook_id,type,user_id)
        SELECT id,'user.updated',NEW.id FROM webhooks WHERE instr(events,',user.updated,') > 0;
END;
CREATE TRIGGER hook_event AFTER INSERT ON events
BEGIN
    INSERT INTO webhook_queue(webhook_id,type,user_id,ts,resource)
        SELECT id,NEW.type,NEW.user_id,NEW.ts,coalesce(CASE
            WHEN NEW.type IN ('node.up','node.down') THEN json_extract(NEW.data_json,'$.node')
            WHEN NEW.type IN ('core.up','core.down') THEN json_extract(NEW.data_json,'$.core')
        END,'') FROM webhooks
        WHERE NEW.type IN ('user.limited','user.expired','user.throttled','user.restored','user.device','core.up','core.down','node.up','node.down')
            AND instr(events,',' || NEW.type || ',') > 0;
END;
