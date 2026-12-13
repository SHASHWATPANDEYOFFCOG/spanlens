package pgstore

// This file is hand-written.

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgreSQL advisory locks are locks on an application-chosen integer key
// with no table behind them. A session-level advisory lock belongs to one
// database connection until it is unlocked or that connection closes, so
// if the process holding it dies, PostgreSQL releases the lock once the
// connection is gone and another instance can take it. That is how exactly
// one api replica runs the alert evaluator.

// Lease is a held advisory lock and the pooled connection that holds it.
type Lease struct {
	conn *pgxpool.Conn
	key  string
}

// TryLead takes the advisory lock for key without waiting. It returns nil
// (and no error) when another session holds it.
func (s *Store) TryLead(ctx context.Context, key string) (*Lease, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire connection for lock: %w", err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtext($1))", key).Scan(&ok); err != nil {
		conn.Release()
		return nil, fmt.Errorf("try advisory lock: %w", err)
	}
	if !ok {
		conn.Release()
		return nil, nil
	}
	return &Lease{conn: conn, key: key}, nil
}

// Alive checks that the connection holding the lock still works. If it
// does not, the lock may already be held by someone else: stop leading.
func (l *Lease) Alive(ctx context.Context) error { return l.conn.Ping(ctx) }

// Release unlocks and returns the connection. If unlocking fails the
// connection is closed instead, which releases the lock server-side.
func (l *Lease) Release(ctx context.Context) {
	if _, err := l.conn.Exec(ctx, "SELECT pg_advisory_unlock(hashtext($1))", l.key); err != nil {
		_ = l.conn.Conn().Close(ctx)
	}
	l.conn.Release()
}
