package storage

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

func readDirectoryMappings(results pgx.BatchResults, st *domain.State) error {
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m domain.DirectoryMapping
		if err := rows.Scan(&m.Namespace, &m.Kind, &m.ExternalID, &m.TargetID, &m.Active, &m.Revision); err != nil {
			return err
		}
		st.DirectoryMappings[domain.DirectoryKey(m.Namespace, m.Kind, m.ExternalID)] = m
	}
	return rows.Err()
}

func readDirectoryGrants(results pgx.BatchResults, st *domain.State) error {
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var g domain.DirectoryGrant
		if err := rows.Scan(&g.Namespace, &g.Kind, &g.TargetID, &g.UserID, &g.Role, &g.Expires); err != nil {
			return err
		}
		st.DirectoryGrants[domain.DirectoryKey(g.Namespace, g.Kind, g.TargetID, g.UserID)] = g
	}
	return rows.Err()
}

func readAccessBlocks(results pgx.BatchResults, st *domain.State) error {
	rows, err := results.Query()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var b domain.AccessBlock
		if err := rows.Scan(&b.Kind, &b.TargetID, &b.UserID); err != nil {
			return err
		}
		st.AccessBlocks[domain.DirectoryKey(b.Kind, b.TargetID, b.UserID)] = b
	}
	return rows.Err()
}

func writeDirectory(ctx context.Context, tx ormTransaction, before, after *domain.State) error {
	keys := make([]string, 0, len(after.DirectoryMappings))
	for key, m := range after.DirectoryMappings {
		if before.DirectoryMappings[key] != m {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		m := after.DirectoryMappings[key]
		old, exists := before.DirectoryMappings[key]
		row := models.DirectoryMapping{Namespace: m.Namespace, Kind: m.Kind, ExternalID: m.ExternalID, TargetID: m.TargetID, Active: m.Active, Revision: m.Revision}
		if exists {
			if err := ormCAS(ctx, "Directory mapping changed", tx.orm.NewUpdate().Model(&row).Column("active", "revision").WherePK().Where("revision = ?", old.Revision)); err != nil {
				return err
			}
		} else if err := ormCAS(ctx, "Directory mapping changed", tx.orm.NewInsert().Model(&row).On("CONFLICT DO NOTHING").Returning("NULL")); err != nil {
			return err
		}
		if !m.Active {
			if _, err := tx.orm.NewDelete().Model((*models.DirectoryGrant)(nil)).
				Where("namespace = ? AND kind = ? AND target_id = ?", m.Namespace, m.Kind, m.TargetID).Exec(ctx); err != nil {
				return err
			}
		}
	}
	grantKeys := make([]string, 0, len(after.DirectoryGrants))
	for key, g := range after.DirectoryGrants {
		if before.DirectoryGrants[key] != g {
			grantKeys = append(grantKeys, key)
		}
	}
	slices.SortFunc(grantKeys, func(a, b string) int {
		left, right := after.DirectoryGrants[a], after.DirectoryGrants[b]
		return strings.Compare(domain.DirectoryKey(left.Namespace, left.Kind, left.MappingExternalID), domain.DirectoryKey(right.Namespace, right.Kind, right.MappingExternalID))
	})
	for _, key := range grantKeys {
		g := after.DirectoryGrants[key]
		var active bool
		err := tx.QueryRow(ctx, `SELECT active FROM krun_directory_mappings WHERE namespace=$1 AND kind=$2 AND external_id=$3 AND target_id=$4 FOR SHARE`,
			g.Namespace, g.Kind, g.MappingExternalID, g.TargetID).Scan(&active)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !active {
			return domain.Conflict("REVISION_CONFLICT", "Directory mapping changed")
		}
		if err != nil {
			return err
		}
		row := models.DirectoryGrant{Namespace: g.Namespace, Kind: g.Kind, TargetID: g.TargetID, UserID: g.UserID, Role: g.Role, ExpiresAt: g.Expires}
		if _, err := tx.orm.NewInsert().Model(&row).On("CONFLICT (namespace,kind,target_id,user_id) DO UPDATE").Set("expires_at = GREATEST(krun_directory_grants.expires_at, EXCLUDED.expires_at)").Set("role = EXCLUDED.role").Returning("NULL").Exec(ctx); err != nil {
			return err
		}
	}
	for key, g := range before.DirectoryGrants {
		if _, ok := after.DirectoryGrants[key]; ok {
			continue
		}
		row := models.DirectoryGrant{Namespace: g.Namespace, Kind: g.Kind, TargetID: g.TargetID, UserID: g.UserID}
		if _, err := tx.orm.NewDelete().Model(&row).WherePK().Where("expires_at <= ?", g.Expires).Exec(ctx); err != nil {
			return err
		}
	}
	for key, b := range after.AccessBlocks {
		if _, ok := before.AccessBlocks[key]; ok {
			continue
		}
		row := models.AccessBlock{Kind: b.Kind, TargetID: b.TargetID, UserID: b.UserID}
		if _, err := tx.orm.NewInsert().Model(&row).On("CONFLICT DO NOTHING").Returning("NULL").Exec(ctx); err != nil {
			return err
		}
	}
	for key, b := range before.AccessBlocks {
		if _, ok := after.AccessBlocks[key]; ok {
			continue
		}
		row := models.AccessBlock{Kind: b.Kind, TargetID: b.TargetID, UserID: b.UserID}
		if _, err := tx.orm.NewDelete().Model(&row).WherePK().Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
