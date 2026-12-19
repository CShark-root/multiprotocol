package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// LocalTraffic is owned by the single sampling loop. Only failed writes need
// a side file. A restored database starts a separate generation.
type LocalTraffic struct {
	store   *Store
	path    string
	pending localBatch
}
type localBatch struct {
	ID      string
	Amounts map[int64]TrafficAmount `json:",omitempty"` // legacy files without timestamps
	Samples []localSample
}
type localSample struct {
	At       time.Time
	Detailed bool
	Amounts  map[int64]TrafficAmount
}

func (s *Store) LocalTraffic(ctx context.Context, dir string) (*LocalTraffic, error) {
	var generation, last string
	if err := s.db.QueryRowContext(ctx, "SELECT generation,receipt FROM local_traffic_state WHERE id=1").Scan(&generation, &last); err != nil {
		return nil, err
	}
	log := &LocalTraffic{store: s, path: filepath.Join(dir, fmt.Sprintf("traffic-%x.pending", sha256.Sum256([]byte(generation))))}
	data, err := os.ReadFile(log.path)
	if errors.Is(err, os.ErrNotExist) {
		return log, nil
	}
	if err != nil {
		return log, err
	}
	var batch localBatch
	if err = json.Unmarshal(data, &batch); err != nil {
		return log, err
	}
	if batch.ID == "" || (len(batch.Amounts) == 0 && len(batch.Samples) == 0) {
		return log, errors.New("invalid local traffic batch")
	}
	if batch.ID == last {
		return log, os.Remove(log.path)
	}
	log.pending = batch
	return log, nil
}

func (l *LocalTraffic) Record(ctx context.Context, amounts map[int64]TrafficAmount, now time.Time, detailed bool) error {
	prior := l.pending.ID
	if len(amounts) == 0 && prior == "" {
		return nil
	}
	err := l.store.inTrafficTx(ctx, func(tx *trafficTx) error {
		if prior != "" {
			if err := addTrafficSample(ctx, tx, l.pending.Amounts, now, detailed); err != nil {
				return err
			}
			for _, sample := range l.pending.Samples {
				if err := recordTraffic(ctx, tx, sample.Amounts, sample.At, sample.Detailed, true); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, "UPDATE local_traffic_state SET receipt=? WHERE id=1", prior); err != nil {
				return err
			}
		}
		return addTrafficSample(ctx, tx, amounts, now, detailed)
	})
	if err == nil {
		l.pending = localBatch{}
		if prior != "" {
			if err := os.Remove(l.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove committed traffic: %w", err)
			}
		}
		return nil
	}
	if prior == "" {
		prior = rand.Text()
	}
	l.pending.ID = prior
	if len(amounts) > 0 {
		// Keep separate timestamps even within a minute: a quota reset can fall between samples.
		l.pending.Samples = append(l.pending.Samples, localSample{At: now, Detailed: detailed, Amounts: maps.Clone(amounts)})
	}
	return errors.Join(err, l.persist())
}

func (l *LocalTraffic) persist() error {
	f, err := os.CreateTemp(filepath.Dir(l.path), ".traffic-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(l.pending); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), l.path)
}
