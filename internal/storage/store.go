package storage

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/uptrace/bun"
)

// Store persists the control plane as one row per entity.
//
// Update and View keep a callback shape so handlers stay readable, but they no
// longer read or write a whole document. Update loads only the partitions the
// mutation may touch, snapshots that state in memory, runs fn, then persists
// just the rows that differ. A mutation of one user never rewrites builds.
//
// No upstream HTTP calls may run inside Update.
type Store struct {
	pool                *pgxpool.Pool
	orm                 *bun.DB
	repositoryTokenKeys RepositoryTokenKeys

	runtimeDone  chan struct{}
	runtimeClose sync.Once
	runtimeHead  atomic.Pointer[RuntimeHeader]
}

// StatePartition selects which tables Update loads and persists. Keeping the
// halves apart means an IAM mutation never shares a transaction with Workers
// rows, which AGENTS.md section 9 requires.
type StatePartition int

const (
	// PartitionIAM covers identity, organizations, permissions and keys.
	PartitionIAM StatePartition = 1 << iota
	// PartitionWorkers covers workers, builds, versions and operations.
	PartitionWorkers
	// PartitionAll loads both halves. Read paths may use it; a mutation must
	// not, because that would put IAM and Workers in one transaction.
	PartitionAll = PartitionIAM | PartitionWorkers
)

func Open(ctx context.Context, dsn string, keys RepositoryTokenKeys) (*Store, error) {
	return openStore(ctx, dsn, keys, false)
}

// OpenTraffic is for the split Runtime and Access listeners only. These
// processes never run the publisher, retention, or management endpoints.
func OpenTraffic(ctx context.Context, dsn string, keys RepositoryTokenKeys) (*Store, error) {
	return openStore(ctx, dsn, keys, true)
}

const trafficApplication = "krun-traffic-0010"

func openStore(ctx context.Context, dsn string, keys RepositoryTokenKeys, traffic bool) (*Store, error) {
	name := ""
	if traffic {
		name = trafficApplication
	}
	pool, err := openNamedPool(ctx, dsn, name)
	if err != nil {
		return nil, err
	}
	if err = initializeStoreForRole(ctx, pool, traffic); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool, orm: newORM(pool), repositoryTokenKeys: keys, runtimeDone: make(chan struct{})}, nil
}

func openPostgresPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	return openNamedPool(ctx, dsn, "")
}

func openNamedPool(ctx context.Context, dsn, name string) (*pgxpool.Pool, error) {
	if dsn == "" {
		return nil, errors.New("PostgreSQL db required")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL db connection string")
	}
	if name != "" {
		config.ConnConfig.RuntimeParams["application_name"] = name
	}
	// Detect connections invalidated by a database restart after sitting idle,
	// without adding an extra Ping round trip to every hot-path query.
	config.ShouldPing = func(_ context.Context, params pgxpool.ShouldPingParams) bool {
		return params.IdleDuration > 30*time.Second
	}
	return pgxpool.NewWithConfig(ctx, config)
}

func (s *Store) Close() {
	s.runtimeClose.Do(func() {
		if s.runtimeDone != nil {
			close(s.runtimeDone)
		}
	})
	if s.orm != nil {
		_ = s.orm.Close()
	}
	s.pool.Close()
}

func (s *Store) RuntimeDone() <-chan struct{} { return s.runtimeDone }

// PoolStats reports current PostgreSQL connection pool counts without exposing
// driver types outside internal/storage.
type PoolStats struct {
	TotalConns    int32
	AcquiredConns int32
	IdleConns     int32
	MaxConns      int32
}

func (s *Store) PoolStats() PoolStats {
	if s == nil || s.pool == nil {
		return PoolStats{}
	}
	stat := s.pool.Stat()
	return PoolStats{
		TotalConns:    stat.TotalConns(),
		AcquiredConns: stat.AcquiredConns(),
		IdleConns:     stat.IdleConns(),
		MaxConns:      stat.MaxConns(),
	}
}

// Ping verifies that the store can serve a query without loading any control
// plane tables.
func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.pool.QueryRow(ctx, `SELECT 1`).Scan(&one)
}

type batchReader func(pgx.BatchResults, *domain.State) error

func (s *Store) runStateBatch(ctx context.Context, st *domain.State, batch *pgx.Batch, readers []batchReader) error {
	if batch.Len() == 0 {
		return nil
	}
	results := s.pool.SendBatch(ctx, batch)
	defer results.Close()
	for _, read := range readers {
		if err := read(results, st); err != nil {
			return err
		}
	}
	return nil
}

func isRetryableReadConnErr(err error) bool {
	if err == nil {
		return false
	}
	if pgconn.SafeToRetry(err) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "57P01", "57P02", "57P03":
			return true
		}
	}
	return false
}

// load reads one or both partitions into a fresh State in a single round trip
// whenever both partitions use batched reads. If a pooled connection was
// terminated by the server before the read completed, it retries once on a
// fresh connection before any mutation callback runs.
func (s *Store) load(ctx context.Context, partition StatePartition) (*domain.State, error) {
	st, err := s.loadOnce(ctx, partition)
	if err != nil && ctx.Err() == nil && isRetryableReadConnErr(err) {
		return s.loadOnce(ctx, partition)
	}
	return st, err
}

func (s *Store) loadOnce(ctx context.Context, partition StatePartition) (*domain.State, error) {
	st := domain.NewState()
	wantIAM := partition&PartitionIAM != 0
	wantWorkers := partition&PartitionWorkers != 0
	if wantWorkers {
		st.Workers = domain.NewWorkerState()
	}
	scope, hasScope := ctx.Value(ReadScopeKey{}).(ReadScope)
	workerActivityOnly := wantWorkers && hasScope && scope.WorkerActivityOnly
	workerSiteBarOnly := wantWorkers && hasScope && scope.WorkerSiteBarOnly

	batch := &pgx.Batch{}
	readers := make([]batchReader, 0, 32)
	if wantIAM {
		queueIAMReads(ctx, batch, &readers)
	}
	if wantWorkers && !workerActivityOnly && !workerSiteBarOnly {
		queueWorkerReads(ctx, batch, &readers)
	}
	if err := s.runStateBatch(ctx, st, batch, readers); err != nil {
		return nil, err
	}
	if workerActivityOnly {
		if err := s.loadWorkerActivity(ctx, st, domain.WorkerNamespace(scope.Organization, scope.Workspace), scope.Worker); err != nil {
			return nil, err
		}
	}
	if workerSiteBarOnly {
		if err := s.loadWorkerSiteBar(ctx, st, domain.WorkerNamespace(scope.Organization, scope.Workspace), scope.Worker); err != nil {
			return nil, err
		}
	}
	return st, nil
}

// Open exposes a read-only snapshot of the requested partitions.
func (s *Store) Open(ctx context.Context, partition StatePartition) (*domain.State, error) {
	return s.load(ctx, partition)
}

// Update loads the requested partitions, applies fn, and persists the diff.
// Returning an error from fn leaves the database untouched.
func (s *Store) Update(ctx context.Context, partition StatePartition, fn func(*domain.State) error) error {
	return s.Mutate(ctx, partition, partition, fn)
}

// Mutate loads loadPartition for reading and persists only persistPartition.
// Workers handlers use it to authorize against IAM while writing Workers rows,
// which keeps IAM and Workers out of a shared transaction (AGENTS.md §9).
func (s *Store) Mutate(ctx context.Context, loadPartition, persistPartition StatePartition, fn func(*domain.State) error) error {
	st, err := s.load(ctx, loadPartition|persistPartition)
	if err != nil {
		return err
	}
	// A read persists nothing, so it needs no pre-image to diff against.
	// Skipping the clone here keeps GET requests to one batched read.
	if persistPartition == 0 {
		if err = fn(st); err != nil {
			if auditErr := s.flushAudits(ctx, deniedAudits(st.PendingAudits)); auditErr != nil {
				return auditErr
			}
			return err
		}
		return s.flushAudits(ctx, st.PendingAudits)
	}
	before, err := domain.CloneState(st)
	if err != nil {
		return err
	}
	if err = fn(st); err != nil {
		if auditErr := s.flushAudits(ctx, deniedAudits(st.PendingAudits)); auditErr != nil {
			return auditErr
		}
		return err
	}
	if persistPartition&PartitionIAM != 0 {
		if err = s.persistIAM(ctx, before, st, st.PendingAudits); err != nil {
			return err
		}
		st.PendingAudits = nil
	}
	if persistPartition&PartitionWorkers != 0 {
		if err = s.persistWorkers(ctx, before, st, st.PendingAudits); err != nil {
			return err
		}
		st.PendingAudits = nil
	}
	return s.flushAudits(ctx, st.PendingAudits)
}

// View runs fn against a read-only snapshot. It never writes.
func (s *Store) View(ctx context.Context, partition StatePartition, fn func(*domain.State) error) error {
	st, err := s.load(ctx, partition)
	if err != nil {
		return err
	}
	return fn(st)
}
