package storage

import (
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
)

func TestPostgresRetentionPreservesHyperdriveWithoutOwnerRecord(t *testing.T) {
	store := postgresTestStore(t)
	ctx := t.Context()
	origin := domain.HyperdriveOrigin{
		HyperdriveConfig: domain.HyperdriveConfig{
			ID: "db", Organization: "missing-workspace", Name: "orders",
			Host: "orders.example.test", Port: 5432, Database: "orders", User: "app",
			Revision: 1, Created: now().Add(-90 * 24 * time.Hour),
		},
		Secret: domain.EncryptedWorkerSecret{Ciphertext: []byte("encrypted"), Nonce: []byte("nonce")},
	}
	if err := store.CreateHyperdrive(ctx, origin); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainExpired(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetHyperdrive(ctx, origin.Organization, origin.ID); err != nil {
		t.Fatalf("retention removed a persistent database configuration: %v", err)
	}
}
