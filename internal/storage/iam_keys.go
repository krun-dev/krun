package storage

import (
	"context"
	"encoding/json"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

// The metadata CAS serializes credential mutations for each API Key.
func writeAPIKeys(ctx context.Context, tx ormTransaction, before, after *domain.State) error {
	for id, key := range after.Keys {
		previous, existed := before.Keys[id]
		if existed && sameAPIKey(previous, key) {
			continue
		}
		policy, err := json.Marshal(key.Policy)
		if err != nil {
			return err
		}
		row := models.APIKey{KeyID: id, OwnerUserID: key.Owner, WorkspaceID: key.Workspace, CreatedBy: key.CreatedBy, OrgID: key.Organization, ScopeKind: key.ScopeKind, Name: key.Name, Prefix: key.Prefix, Policy: policy, ExpiresAt: key.Expires, Revoked: key.Revoked, Revision: key.Revision}
		if !existed {
			if err := ormCAS(ctx, "Key changed", tx.orm.NewInsert().Model(&row).Column("key_id", "owner_user_id", "workspace_id", "created_by", "org_id", "scope_kind", "name", "prefix", "policy", "expires_at", "revoked", "revision").On("CONFLICT (key_id) DO NOTHING").Returning("NULL")); err != nil {
				return err
			}
		} else if err := ormCAS(ctx, "Key changed", tx.orm.NewUpdate().Model(&row).Column("owner_user_id", "workspace_id", "created_by", "org_id", "scope_kind", "name", "prefix", "policy", "expires_at", "revoked", "revision").WherePK().Where("revision = ?", previous.Revision)); err != nil {
			return err
		}
	}
	for id, previous := range before.Keys {
		if _, exists := after.Keys[id]; exists {
			continue
		}
		row := models.APIKey{KeyID: id}
		if err := ormCAS(ctx, "Key changed", tx.orm.NewDelete().Model(&row).WherePK().Where("revision = ?", previous.Revision)); err != nil {
			return err
		}
		if _, err := tx.orm.NewDelete().Model((*models.APIKeyCredential)(nil)).Where("key_id = ?", id).Exec(ctx); err != nil {
			return err
		}
	}
	for id, hash := range after.KeyHashes {
		if until, rotating := after.PendingKeyRotation[id]; rotating {
			if _, err := tx.Exec(ctx, `DELETE FROM krun_api_key_credentials WHERE key_id=$1 AND expires_at IS NOT NULL`, id); err != nil {
				return err
			}
			if !until.IsZero() {
				if _, err := tx.Exec(ctx, `UPDATE krun_api_key_credentials SET expires_at=$2
					WHERE key_id=$1 AND expires_at IS NULL AND hash<>$3`, id, until, hash); err != nil {
					return err
				}
			}
		}
		if previous, exists := before.KeyHashes[id]; exists && previous == hash {
			continue
		}
		row := models.APIKeyCredential{KeyID: id, Hash: hash}
		if _, err := tx.orm.NewInsert().Model(&row).On("CONFLICT (key_id) WHERE expires_at IS NULL DO UPDATE").
			Set("hash = EXCLUDED.hash").Returning("NULL").Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
func writeInvitations(ctx context.Context, tx ormTransaction, before, after map[string]time.Time) error {
	for key, expiry := range after {
		if previous, exists := before[key]; exists && previous.Equal(expiry) {
			continue
		}
		source, subject := splitNulKey(key)
		row := models.Invitation{Source: source, Subject: subject, ExpiresAt: expiry}
		if _, err := tx.orm.NewInsert().Model(&row).On("CONFLICT (source, subject) DO UPDATE").Set("expires_at = EXCLUDED.expires_at").Returning("NULL").Exec(ctx); err != nil {
			return err
		}
	}
	for key := range before {
		if _, exists := after[key]; exists {
			continue
		}
		source, subject := splitNulKey(key)
		row := models.Invitation{Source: source, Subject: subject}
		if _, err := tx.orm.NewDelete().Model(&row).WherePK().Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
