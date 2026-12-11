package storage

import (
	"context"
	"encoding/json"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
	"github.com/uptrace/bun"
)

type repositoryConnectStatePayload struct {
	User         string `json:"user_id"`
	Provider     string `json:"provider_id"`
	Organization string `json:"org_id"`
	Browser      string `json:"browser_hash"`
}

func repositoryConnectUpsert(db bun.IDB, state string, pending domain.WorkerRepositoryConnectState) (*bun.InsertQuery, error) {
	payload, err := json.Marshal(repositoryConnectStatePayload{
		User:         pending.User,
		Provider:     pending.Provider,
		Organization: pending.Organization,
		Browser:      pending.Browser,
	})
	if err != nil {
		return nil, err
	}
	row := models.AuthState{StateHash: state, Kind: "repository_connect", Payload: payload, ExpiresAt: pending.Expires}
	return db.NewInsert().Model(&row).On("CONFLICT (state_hash) DO UPDATE").Set("kind = EXCLUDED.kind").Set("payload = EXCLUDED.payload").Set("expires_at = EXCLUDED.expires_at").Set("consumed = false").Returning("NULL"), nil
}
func (s *Store) repositoryConnectionUpsert(ctx context.Context, db bun.IDB, connection domain.WorkerRepositoryConnection) error {
	access, refresh, err := s.repositoryTokenKeys.seal(connection)
	if err != nil {
		return err
	}

	var expiry *time.Time
	if !connection.ExpiresAt.IsZero() {
		value := connection.ExpiresAt
		expiry = &value
	}
	row := models.RepositoryConnection{
		UserID: connection.User, ProviderID: connection.Provider,
		AccessTokenCiphertext: access, RefreshTokenCiphertext: refresh,
		TokenKeyVersion: s.repositoryTokenKeys.Active, TokenType: connection.TokenType,
		ExpiresAt: expiry, RefreshState: "ready", ConnectedAt: connection.ConnectedAt,
	}
	_, err = db.NewInsert().Model(&row).
		Value("token_revision", "nextval('krun_repository_token_revision_seq')").
		On("CONFLICT (user_id, provider_id) DO UPDATE").
		Set("access_token_ciphertext = EXCLUDED.access_token_ciphertext").
		Set("refresh_token_ciphertext = EXCLUDED.refresh_token_ciphertext").
		Set("token_key_version = EXCLUDED.token_key_version").
		Set("token_type = EXCLUDED.token_type").
		Set("expires_at = EXCLUDED.expires_at").
		Set("token_revision = nextval('krun_repository_token_revision_seq')").
		Set("refresh_state = 'ready'").
		Set("refresh_claimed_at = NULL").
		Set("reconnect_required = false").
		Set("connected_at = EXCLUDED.connected_at").
		Returning("NULL").Exec(ctx)
	return err
}
