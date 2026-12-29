package store

import "context"

// Each statement commits separately to release the single app connection
// between chunks. The cutoff stays fixed. On cancellation the next sweep
// resumes from the remaining rows without repeating committed work.
func (s *Store) deleteBatches(ctx context.Context, query string, cutoff any) error {
	const batchSize = 1000
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := s.db.ExecContext(ctx, query, cutoff, batchSize)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n < batchSize {
			return err
		}
	}
}
