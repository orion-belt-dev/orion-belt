package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

var idpPollMigrations = []string{
	`CREATE TABLE IF NOT EXISTS idp_refresh_tokens (
		user_id VARCHAR(36) PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		issuer TEXT NOT NULL,
		subject TEXT NOT NULL,
		sealed BYTEA NOT NULL,
		version BIGINT NOT NULL DEFAULT 1,
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		polled_at TIMESTAMPTZ
	)`,
}

// idpPollLockKey is the pg_try_advisory_lock key held for one poll round.
const idpPollLockKey int64 = 0x0b1d_9011

func (s *PostgresStore) PutIdPRefreshToken(ctx context.Context, t *common.IdPRefreshToken) error {
	err := s.db.QueryRowContext(ctx, `INSERT INTO idp_refresh_tokens (user_id, issuer, subject, sealed)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) DO UPDATE SET issuer=EXCLUDED.issuer, subject=EXCLUDED.subject,
			sealed=EXCLUDED.sealed, version=idp_refresh_tokens.version+1, updated_at=NOW()
		RETURNING version`,
		t.UserID, t.Issuer, t.Subject, t.Sealed).Scan(&t.Version)
	if err != nil {
		return fmt.Errorf("put idp refresh token: %w", err)
	}
	return nil
}

func (s *PostgresStore) ListIdPRefreshTokens(ctx context.Context) ([]*common.IdPRefreshToken, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT user_id, issuer, subject, sealed, version, polled_at FROM idp_refresh_tokens ORDER BY polled_at NULLS FIRST, user_id`)
	if err != nil {
		return nil, fmt.Errorf("list idp refresh tokens: %w", err)
	}
	defer rows.Close()
	var out []*common.IdPRefreshToken
	for rows.Next() {
		t := &common.IdPRefreshToken{}
		var polled sql.NullTime
		if err := rows.Scan(&t.UserID, &t.Issuer, &t.Subject, &t.Sealed, &t.Version, &polled); err != nil {
			return nil, fmt.Errorf("scan idp refresh token: %w", err)
		}
		if polled.Valid {
			at := common.FromDBTimestamp(polled.Time)
			t.PolledAt = &at
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list idp refresh tokens: %w", err)
	}
	return out, nil
}

func (s *PostgresStore) UpdateIdPRefreshToken(ctx context.Context, userID string, version int64, sealed []byte, polledAt time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE idp_refresh_tokens
		SET sealed=COALESCE($3, sealed), polled_at=$4,
			version=CASE WHEN $3::BYTEA IS NULL THEN version ELSE version+1 END,
			updated_at=CASE WHEN $3::BYTEA IS NULL THEN updated_at ELSE NOW() END
		WHERE user_id=$1 AND version=$2`,
		userID, version, sealed, polledAt)
	if err != nil {
		return false, fmt.Errorf("update idp refresh token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("update idp refresh token: %w", err)
	}
	return n == 1, nil
}

func (s *PostgresStore) DeleteIdPRefreshToken(ctx context.Context, userID string, version int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM idp_refresh_tokens WHERE user_id=$1 AND version=$2`, userID, version)
	if err != nil {
		return false, fmt.Errorf("delete idp refresh token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete idp refresh token: %w", err)
	}
	return n == 1, nil
}

func (s *PostgresStore) WithIdPPollLock(ctx context.Context, fn func(context.Context) error) (bool, error) {
	// A session lock lives on one connection: hold that connection for the
	// round and unlock on it.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return false, fmt.Errorf("idp poll lock: %w", err)
	}
	defer conn.Close()
	var got bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, idpPollLockKey).Scan(&got); err != nil {
		return false, fmt.Errorf("idp poll lock: %w", err)
	}
	if !got {
		return false, nil
	}
	defer func() {
		// A fresh context: the round's may be cancelled, and a lock left
		// on a pooled connection would block every later round.
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock($1)`, idpPollLockKey); err != nil {
			// Closing the connection releases the lock; make sure the
			// pool does not reuse it.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	return true, fn(ctx)
}
