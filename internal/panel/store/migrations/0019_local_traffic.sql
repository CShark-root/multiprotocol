CREATE TABLE local_traffic_state (
    id INTEGER PRIMARY KEY CHECK(id=1),
    generation TEXT NOT NULL,
    receipt TEXT NOT NULL DEFAULT ''
);
INSERT INTO local_traffic_state(id,generation) VALUES(1,hex(randomblob(16)));
