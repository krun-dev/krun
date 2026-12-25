package domain

import (
	"net/url"
	"strings"
)

// Zero values inherit the operator's installation defaults.
type SiteBarSettings struct {
	Disabled        bool   `json:"disabled"`
	Revision        int    `json:"revision"`
	GuideURL        string `json:"guide_url"`
	AutoHideSeconds int    `json:"auto_hide_seconds"`
}

func ValidSiteBarGuide(raw string) bool {
	if raw == "" {
		return true
	}
	guide, err := url.Parse(raw)
	return err == nil && len(raw) <= 2048 && guide.Scheme == "https" && guide.Hostname() != "" && guide.User == nil && !strings.ContainsAny(raw, "\\ \r\n\t")
}
