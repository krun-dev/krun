package iam

import (
	"strings"

	"github.com/krun-dev/krun/internal/domain"
)

type SiteBarUpdate struct {
	Enabled         *bool   `json:"enabled"`
	Revision        *int    `json:"expected_revision"`
	GuideURL        *string `json:"guide_url"`
	AutoHideSeconds *int    `json:"auto_hide_seconds"`
}

func (s Service) UpdateSiteBar(st *domain.State, input SiteBarUpdate) error {
	if input.Enabled == nil || input.Revision == nil {
		return domain.Invalid("INVALID_REQUEST", "enabled and expected_revision are required")
	}
	next := st.GlobalSiteBar
	if *input.Revision != next.Revision {
		return domain.Conflict("REVISION_CONFLICT", "Global site bar configuration changed")
	}
	next.Disabled = !*input.Enabled
	if input.GuideURL != nil {
		next.GuideURL = strings.TrimSpace(*input.GuideURL)
		if !domain.ValidSiteBarGuide(next.GuideURL) {
			return domain.Invalid("INVALID_REQUEST", "Guide must be a valid HTTPS URL without credentials (max 2048 bytes)")
		}
	}
	if input.AutoHideSeconds != nil {
		next.AutoHideSeconds = *input.AutoHideSeconds
		if next.AutoHideSeconds < 0 || next.AutoHideSeconds > 86400 {
			return domain.Invalid("INVALID_REQUEST", "Auto-hide must be 1 to 86400 seconds or 0 to inherit")
		}
	}
	if next != st.GlobalSiteBar {
		next.Revision++
		st.GlobalSiteBar = next
	}
	return nil
}
