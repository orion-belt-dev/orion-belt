package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/orion-belt-dev/orion-belt/pkg/apperr"
	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// ErrIdentityBound is returned when a provider identity cannot be bound
// because the user already has another one, or another user has it.
var ErrIdentityBound error = apperr.Conflictf("account is bound to another single sign-on identity")

// idpIdentityMigrations keep which provider identity (issuer and subject)
// each account signs in with. Users whose subject is known from the group
// poll start out bound to it.
var idpIdentityMigrations = []string{
	`DO $$
	BEGIN
		IF to_regclass('user_idp_identities') IS NULL THEN
			CREATE TABLE user_idp_identities (
				issuer TEXT NOT NULL,
				subject TEXT NOT NULL,
				user_id VARCHAR(36) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (issuer, subject),
				UNIQUE (user_id, issuer)
			);
			INSERT INTO user_idp_identities (issuer, subject, user_id)
				SELECT issuer, subject, user_id FROM idp_refresh_tokens ON CONFLICT DO NOTHING;
		END IF;
	END $$`,
}

func (s *PostgresStore) GetUserByIdPIdentity(ctx context.Context, issuer, subject string) (*common.User, error) {
	var id string
	err := s.db.QueryRowContext(ctx,
		`SELECT user_id FROM user_idp_identities WHERE issuer = $1 AND subject = $2`, issuer, subject).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get idp identity: %w", err)
	}
	return s.GetUser(ctx, id)
}

func (s *PostgresStore) BindIdPIdentity(ctx context.Context, userID, issuer, subject string) (bool, error) {
	// The constraints decide between concurrent sign-ins.
	res, err := s.db.ExecContext(ctx, `INSERT INTO user_idp_identities (issuer, subject, user_id)
		VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, issuer, subject, userID)
	if err != nil {
		return false, fmt.Errorf("bind idp identity: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return false, fmt.Errorf("bind idp identity: %w", err)
	} else if n == 1 {
		return true, nil
	}
	var same bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user_idp_identities
		WHERE issuer = $1 AND subject = $2 AND user_id = $3)`, issuer, subject, userID).Scan(&same); err != nil {
		return false, fmt.Errorf("bind idp identity: %w", err)
	}
	if !same {
		return false, ErrIdentityBound
	}
	return false, nil
}

func (s *PostgresStore) UnbindIdPIdentities(ctx context.Context, userID string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM user_idp_identities WHERE $1 = '' OR user_id = $1`, userID)
	if err != nil {
		return 0, fmt.Errorf("unbind idp identities: %w", err)
	}
	return res.RowsAffected()
}
