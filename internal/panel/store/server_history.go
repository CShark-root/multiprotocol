package store

import (
	"context"
	"time"
)

// Rates are bytes per second. A nil metric means unavailable, not zero.
type ServerMetrics struct {
	CPU    *float64 `json:"cpu"`
	Load   *float64 `json:"load"`
	Memory *float64 `json:"memory"`
	Disk   *float64 `json:"disk"`
	RX     *float64 `json:"rx"`
	TX     *float64 `json:"tx"`
}

type ServerSample struct {
	ServerMetrics
	NodeID int64
	Uptime int64
}

type ServerBucket struct {
	ServerMetrics
	Uptime   *float64 `json:"uptime"`
	Start    int64    `json:"start"`
	Count    int      `json:"count"`
	Restarts int      `json:"restarts"`
}

const historyMinutes = 30 * 24 * 60

// SaveServerSamples also prunes on an empty poll. Node deletion can race
// the collector; never recreate rows for a server that has been removed.
func (s *Store) SaveServerSamples(ctx context.Context, now time.Time, samples []ServerSample) error {
	minute := now.Unix() / 60
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM server_history WHERE minute <= ?", minute-historyMinutes); err != nil {
		return err
	}
	for _, v := range samples {
		_, err = tx.ExecContext(ctx, `INSERT INTO server_history
   (node_id, minute, load_pct, mem_pct, disk_pct, rx, tx, uptime, restarted,cpu_pct)
   SELECT ?1,?2,?3,?4,?5,?6,?7,nullif(?8,0),
    coalesce((SELECT ?8 > 0 AND uptime > ?8 FROM server_history
     WHERE node_id=?1 AND minute < ?2 ORDER BY minute DESC LIMIT 1),0),?9
   WHERE ?1=0 OR EXISTS(SELECT 1 FROM nodes WHERE id=?1)
   ON CONFLICT(node_id,minute) DO UPDATE SET
     cpu_pct=excluded.cpu_pct,load_pct=excluded.load_pct,mem_pct=excluded.mem_pct,disk_pct=excluded.disk_pct,
     rx=excluded.rx,tx=excluded.tx,uptime=excluded.uptime,restarted=excluded.restarted`,
			v.NodeID, minute, v.Load, v.Memory, v.Disk, v.RX, v.TX, v.Uptime, v.CPU)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ServerHistory returns nonempty bins in [from,to), with times in Unix seconds.
// Missing bins must remain gaps on the client. AVG ignores unavailable metrics.
func (s *Store) ServerHistory(ctx context.Context, nodeID, from, to, step int64) ([]ServerBucket, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ?1 + ((minute*60-?1)/?2)*?2 AS start,
  count(*), avg(cpu_pct),avg(load_pct), avg(mem_pct), avg(disk_pct), avg(rx), avg(tx), avg(uptime), sum(restarted)
  FROM server_history WHERE node_id=?3 AND minute>=?1/60 AND minute<?4/60 GROUP BY start ORDER BY start`,
		from, step, nodeID, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServerBucket{}
	for rows.Next() {
		var b ServerBucket
		if err := rows.Scan(&b.Start, &b.Count, &b.CPU, &b.Load, &b.Memory, &b.Disk, &b.RX, &b.TX, &b.Uptime, &b.Restarts); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Uptime is a counter. Use individual samples, never a bucket average, to
// estimate the boot time and preserve gaps even in the monthly view.
type UptimeEvent struct {
	Kind  string `json:"kind"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
}
type UptimeReport struct {
	Latest   int64         `json:"latest"`
	Seconds  int64         `json:"seconds"`
	Restarts int           `json:"restarts"`
	Missing  int64         `json:"missing"`
	Events   []UptimeEvent `json:"events"`
	Total    int           `json:"total"`
}

func (s *Store) UptimeHistory(ctx context.Context, nodeID, from, end int64) (UptimeReport, error) {
	r := UptimeReport{Events: []UptimeEvent{}}
	rows, err := s.db.QueryContext(ctx, `SELECT minute*60, uptime, restarted FROM server_history
 WHERE node_id=? AND minute>=? AND minute<? AND uptime>0 ORDER BY minute DESC`, nodeID, from/60, end/60)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	add := func(kind string, start, stop int64) {
		r.Total++
		if len(r.Events) < 50 {
			r.Events = append(r.Events, UptimeEvent{kind, start, stop})
		}
	}
	// The current minute is still being collected.
	next := end - 60
	for rows.Next() {
		var ts, seconds int64
		var restart bool
		if err := rows.Scan(&ts, &seconds, &restart); err != nil {
			return r, err
		}
		if r.Latest == 0 {
			r.Latest = ts
			r.Seconds = seconds
		}
		if next > ts+60 {
			r.Missing += (next - ts - 60) / 60
			add("gap", ts+60, next)
		}
		if restart {
			r.Restarts++
			add("restart", ts, ts)
		}
		next = ts
	}
	if err := rows.Err(); err != nil {
		return r, err
	}
	if next > from {
		r.Missing += (next - from) / 60
		add("gap", from, next)
	}
	return r, nil
}
