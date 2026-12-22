package auth

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/krun-dev/krun/internal/domain"
)

func TestEnsurePersonalOrganizationTruncatesUTF8Safely(t *testing.T) {
	st := domain.NewState()
	user := domain.User{
		ID:   "usr_0123456789abcdef0123456789abcdef",
		Name: strings.Repeat("中文昵称", 20), // 240 bytes, 128 lands mid-rune
	}

	if err := ensurePersonalOrganization(st, user, ""); err != nil {
		t.Fatalf("ensurePersonalOrganization failed: %v", err)
	}
	if len(st.Organizations) != 1 {
		t.Fatalf("expected 1 organization, got %d", len(st.Organizations))
	}
	for _, org := range st.Organizations {
		if !utf8.ValidString(org.Name) {
			t.Fatalf("organization name is not valid UTF-8: %q", org.Name)
		}
		if len(org.Name) > 128 {
			t.Fatalf("organization name exceeds 128 bytes: %d", len(org.Name))
		}
		if org.Name == "" {
			t.Fatal("organization name must not be empty")
		}
	}
}
