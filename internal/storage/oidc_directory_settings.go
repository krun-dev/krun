package storage

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
)

func (s *Store) OIDCDirectorySettings(ctx context.Context, provider, source string) (domain.OIDCDirectorySettings, error) {
	row := domain.OIDCDirectorySettings{
		OIDCDirectoryRevision: domain.OIDCDirectoryRevision{ProviderID: provider, SourceID: source},
	}
	err := s.pool.QueryRow(ctx, `SELECT revision, enabled, settings, user_id_claim FROM krun_oidc_directory_settings
		WHERE provider_id=$1 AND source_id=$2`, provider, source).Scan(&row.Revision, &row.Enabled, &row.Settings, &row.UserIDClaim)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, nil
	}
	return row, err
}

func lockOIDCDirectorySettings(ctx context.Context, tx ormTransaction, key domain.OIDCDirectoryRevision) error {
	// The lock also covers logins before the first override row exists.
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('krun-oidc-directory:' || $1, 0))`, key.ProviderID)
	return err
}

func checkOIDCDirectoryLogin(ctx context.Context, tx ormTransaction, expected domain.OIDCDirectoryRevision) error {
	if err := lockOIDCDirectorySettings(ctx, tx, expected); err != nil {
		return err
	}
	var revision int
	err := tx.QueryRow(ctx, `SELECT revision FROM krun_oidc_directory_settings WHERE provider_id=$1 AND source_id=$2`,
		expected.ProviderID, expected.SourceID).Scan(&revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if revision != expected.Revision {
		return domain.ForbiddenCode("AUTH_STATE_INVALID", "Login configuration changed")
	}
	return nil
}

func persistOIDCDirectorySettings(ctx context.Context, tx ormTransaction, settings domain.OIDCDirectorySettings) error {
	if err := lockOIDCDirectorySettings(ctx, tx, settings.OIDCDirectoryRevision); err != nil {
		return err
	}
	var (
		count int64
		err   error
	)
	if settings.Revision == 1 {
		tag, writeErr := tx.Exec(ctx, `INSERT INTO krun_oidc_directory_settings (provider_id, source_id, revision, enabled, settings, user_id_claim)
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`,
			settings.ProviderID, settings.SourceID, settings.Revision, settings.Enabled, settings.Settings, settings.UserIDClaim)
		count, err = tag.RowsAffected(), writeErr
	} else {
		tag, writeErr := tx.Exec(ctx, `UPDATE krun_oidc_directory_settings SET revision=$3, enabled=$4, settings=$5, user_id_claim=$6
			WHERE provider_id=$1 AND source_id=$2 AND revision=$3 - 1`,
			settings.ProviderID, settings.SourceID, settings.Revision, settings.Enabled, settings.Settings, settings.UserIDClaim)
		count, err = tag.RowsAffected(), writeErr
	}
	if err != nil {
		return err
	}
	if count != 1 {
		return domain.Conflict("REVISION_CONFLICT", "OIDC directory settings changed")
	}
	return nil
}
