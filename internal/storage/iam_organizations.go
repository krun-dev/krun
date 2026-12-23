package storage

import (
	"context"
	"encoding/json"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

func writeOrganizations(ctx context.Context, tx ormTransaction, before, after map[string]domain.Organization) error {
	for id, organization := range after {
		previous, existed := before[id]
		if existed && previous.Name == organization.Name && previous.FullName == organization.FullName &&
			previous.Revision == organization.Revision && previous.Admission == organization.Admission &&
			sameStrings(previous.Sources, organization.Sources) {
			continue
		}
		sources := organization.Sources
		if sources == nil {
			sources = []string{}
		}
		sourcesJSON, err := json.Marshal(sources)
		if err != nil {
			return err
		}
		row := models.Organization{
			OrgID: id, ShortName: organization.ShortName,
			Name: organization.Name, FullName: organization.FullName,
			Sources: sourcesJSON, Revision: organization.Revision,
			RequireOrgMembership: organization.Admission.RequireOrgMembership,
			DisablePersonalKeys:  organization.Admission.DisablePersonalKeys,
			DisableMachineKeys:   organization.Admission.DisableMachineKeys,
		}
		if !existed {
			insert := tx.orm.NewInsert().Model(&row).Column(
				"org_id", "short_name", "name", "full_name", "sources", "revision",
				"require_org_membership", "disable_personal_keys", "disable_machine_keys",
			).On("CONFLICT DO NOTHING").Returning("NULL")
			if err := insertLocator(ctx, "Organization short name already exists", insert); err != nil {
				return err
			}
			continue
		}
		update := tx.orm.NewUpdate().Model(&row).Column(
			"name", "full_name", "sources", "revision",
			"require_org_membership", "disable_personal_keys", "disable_machine_keys",
		).WherePK().Where("revision = ?", previous.Revision)
		if err := ormCAS(ctx, "Organization changed", update); err != nil {
			return err
		}
	}
	for id, previous := range before {
		if _, exists := after[id]; exists {
			continue
		}
		row := models.Organization{OrgID: id}
		if _, err := tx.Exec(ctx, `DELETE FROM krun_org_invitation_redemptions WHERE invitation_id IN (SELECT invitation_id FROM krun_org_invitation_links WHERE org_id=$1)`, id); err != nil {
			return err
		}
		if _, err := tx.orm.NewDelete().Model((*models.OrgInvitationLink)(nil)).Where("org_id = ?", id).Exec(ctx); err != nil {
			return err
		}
		if err := ormCAS(ctx, "Organization changed", tx.orm.NewDelete().Model(&row).WherePK().Where("revision = ?", previous.Revision)); err != nil {
			return err
		}
	}
	return nil
}
func writeMembers(ctx context.Context, tx ormTransaction, before, after map[string]domain.Member) error {
	for key, member := range after {
		if _, exists := before[key]; exists {
			continue
		}
		row := models.Member{OrgID: member.Organization, UserID: member.User}
		if _, err := tx.orm.NewInsert().Model(&row).Column("org_id", "user_id").On("CONFLICT DO NOTHING").Returning("NULL").Exec(ctx); err != nil {
			return err
		}
	}
	for key, member := range before {
		if _, exists := after[key]; exists {
			continue
		}
		row := models.Member{OrgID: member.Organization, UserID: member.User}
		if _, err := tx.orm.NewDelete().Model(&row).WherePK().Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}
