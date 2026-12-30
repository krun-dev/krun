package auth

import "testing"

func TestWranglerDefaultBillingScopeIsNotGranted(t *testing.T) {
	// Wrangler 4.173.1 requests billing:write by default. Consent and tokens
	// must include only the subset implemented by the platform.
	got, err := NormalizeOAuthScopes(OAuthWranglerClient, "account:read billing:write workers:write offline_access")
	if err != nil || got != "account:read offline_access workers:write" {
		t.Fatalf("unexpected grant %q, err=%v", got, err)
	}
	for _, raw := range []string{"billing:write offline_access", "workers:write unknown:write"} {
		if _, err := NormalizeOAuthScopes(OAuthWranglerClient, raw); err == nil {
			t.Fatalf("unexpected success for %q", raw)
		}
	}
}
