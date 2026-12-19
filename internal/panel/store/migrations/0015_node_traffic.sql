-- Agents send one batch at a time and repeat it until acknowledged.
ALTER TABLE nodes ADD COLUMN last_traffic_id TEXT NOT NULL DEFAULT '';
