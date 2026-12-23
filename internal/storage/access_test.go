package storage

import (
	"errors"
	"testing"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/testpgx"
)

func TestAccessMigrationPreservesExistingSessions(t *testing.T) {
	ctx := t.Context()
	schema := testpgx.NewSchema(t, "krun_access_upgrade")
	migrations, err := sqlMigrations()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := schema.Admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL search_path TO "+schema.Name); err != nil {
		t.Fatal(err)
	}
	if err := createMigrationLedger(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := applyPendingMigrations(ctx, tx, migrations[:4]); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO worker_runtime_sessions(pod_uid,pool,config_epoch,session_id)
		VALUES('old-pod','pool','epoch','session')`); err != nil {
		t.Fatal(err)
	}
	if applied, err := migratePendingSchema(ctx, tx, migrations[:5], true); err != nil || !applied {
		t.Fatalf("upgrade from 0004: applied=%v err=%v", applied, err)
	}
	if err := checkServingMigrationLedger(ctx, tx, migrations[:4]); err != nil {
		t.Fatal(err)
	}
	var access bool
	err = tx.QueryRow(ctx, `SELECT access_protocol FROM worker_runtime_sessions
		WHERE pod_uid='old-pod' AND session_id='session'`).Scan(&access)
	if err != nil || access {
		t.Fatalf("pre-upgrade session access=%v err=%v", access, err)
	}
}

func accessTestStore(t *testing.T) *Store {
	t.Helper()
	s := postgresTestStore(t)
	_, err := s.pool.Exec(t.Context(), `INSERT INTO krun_worker_environments(worker_id,env_name) VALUES('w','production')`)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAccessPropagationRequiresNegotiation(t *testing.T) {
	ctx := t.Context()
	s := accessTestStore(t)
	status := func() domain.RuntimePropagation {
		t.Helper()
		p, err := s.AccessPropagation(ctx, "pool", "w", "production", []string{"pod"}, true)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	initial := status()
	if err := s.OpenRuntimeSession(ctx, "pool", "pod", initial.Epoch, "old"); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchRuntimeSession(ctx, "pod", "old", true, true); err != nil {
		t.Fatal(err)
	}
	if p := status(); p.State != "unknown" || p.Unknown != 1 {
		t.Fatalf("legacy runtime counted as ready: %+v", p)
	}
	if err := s.OpenRuntimeSessionWithAccess(ctx, "pool", "pod", initial.Epoch, "new", true); err != nil {
		t.Fatal(err)
	}
	if err := s.TouchRuntimeSession(ctx, "pod", "new", true, true); err != nil {
		t.Fatal(err)
	}
	if p := status(); p.State != "current" || p.Unsubscribed != 1 || p.Applied != 0 {
		t.Fatalf("fresh inventory without a local copy: %+v", p)
	}
}

func TestAccessRequiresExclusiveHostname(t *testing.T) {
	ctx := t.Context()
	s := accessTestStore(t)
	change := AccessChange{Action: "update", Actor: "admin", Settings: domain.AccessSettings{
		PolicyVersion: 1, Mode: "authenticated", Providers: []string{"corp"},
		SessionDuration: "24h", IdentityDelivery: "headers", IdentityFields: []string{},
		Allow: []domain.AccessRule{}, Exclude: []domain.AccessRule{}, BypassPaths: []string{},
	}}
	shared := func(err error) {
		t.Helper()
		var problem *domain.APIError
		if !errors.As(err, &problem) || problem.Code != "ACCESS_SHARED_HOST" {
			t.Fatalf("expected exclusive host conflict, got %v", err)
		}
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO krun_worker_hostname_routes(host,match_type,path,worker_id,enabled)
		VALUES('example.org','prefix','/reports','w',true)`); err != nil {
		t.Fatal(err)
	}
	shared(s.ChangeAccess(ctx, "w", "production", change))
	if _, err := s.pool.Exec(ctx, `UPDATE krun_worker_hostname_routes SET path='/' WHERE worker_id='w'`); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangeAccess(ctx, "w", "production", change); err != nil {
		t.Fatal(err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	check := func(routes ...domain.ManagedHostnameRoute) error {
		return checkManagedAccess(ctx, tx, domain.ManagedHostname{Host: "example.org", Routes: routes})
	}
	root := domain.ManagedHostnameRoute{Match: "prefix", Path: "/", Worker: "w", Enabled: true}
	if err := check(root); err != nil {
		t.Fatal(err)
	}
	shared(check(domain.ManagedHostnameRoute{Match: "exact", Path: "/", Worker: "w", Enabled: true}))
	shared(check(root, domain.ManagedHostnameRoute{Match: "prefix", Path: "/other", Worker: "w2", Enabled: true}))
	shared(check(root, domain.ManagedHostnameRoute{Match: "exact", Path: "/other", Origin: "https://other.test", Enabled: true}))
}

func TestAccessTokenRotationAndCleanup(t *testing.T) {
	ctx := t.Context()
	s := accessTestStore(t)
	_, err := s.pool.Exec(ctx, `INSERT INTO krun_access_policies(worker_id,env_name,aud,mode,providers,
		allow_rules,exclude_rules,bypass_paths,identity_delivery,identity_fields,session_duration,policy_version)
		VALUES('w','production','aud','authenticated','{corp}','[]','[]','{}','headers','{}','24h',2);
		INSERT INTO krun_access_service_tokens(worker_id,env_name,client_id,name,secret_hash,expires_at)
		SELECT 'w','production',i::text,'token','hash',now()+interval '1 day' FROM generate_series(1,100) i`)
	if err != nil {
		t.Fatal(err)
	}
	create := AccessChange{Actor: "admin", Action: "token.create", Token: domain.AccessServiceToken{
		ClientID: "new", Name: "build", SecretHash: "hash", ExpiresAt: time.Now().Add(time.Hour),
	}}
	var problem *domain.APIError
	if err := s.ChangeAccess(ctx, "w", "production", create); !errors.As(err, &problem) || problem.Code != "ACCESS_TOKEN_LIMIT" {
		t.Fatalf("active token limit not enforced: %v", err)
	}
	revoke := AccessChange{Actor: "admin", Action: "token.revoke", Token: domain.AccessServiceToken{ClientID: "1"}}
	if err := s.ChangeAccess(ctx, "w", "production", revoke); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangeAccess(ctx, "w", "production", create); err != nil {
		t.Fatal(err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := deleteWorkerAccess(ctx, tx, "w", "production"); err != nil {
		t.Fatal(err)
	}
	var remains bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM krun_access_policies)
		OR EXISTS(SELECT FROM krun_access_service_tokens)`).Scan(&remains)
	if err != nil || remains {
		t.Fatalf("remaining credentials=%v err=%v", remains, err)
	}
}
