package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/storage/models"
)

type loginStatePayload struct {
	Provider    string `json:"provider"`
	Browser     string `json:"browser_hash"`
	Fingerprint string `json:"fingerprint"`
	Verifier    string `json:"verifier"`
	Nonce       string `json:"nonce"`
	ReturnTo    string `json:"return_to"`
	Generation  int    `json:"generation"`
}

// beginLoginState advances one browser generation and inserts the OAuth state
// in the same transaction. Concurrent starts cannot create two valid states at
// the same generation.
func (s *Store) BeginLoginState(ctx context.Context, browserHash string, expected domain.Browser, stateHash string, login domain.Login) (domain.Login, error) {
	tx, err := s.beginORMTransaction(ctx)
	if err != nil {
		return domain.Login{}, err
	}
	defer tx.Rollback(ctx)
	var generation int
	err = tx.orm.NewUpdate().Model((*models.Browser)(nil)).
		Set("generation = generation + 1").
		Where("browser_hash = ?", browserHash).
		Where("generation = ?", expected.Generation).
		Where("csrf = ?", expected.CSRF).
		Where("expires_at > now()").
		Returning("generation").
		Scan(ctx, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Login{}, domain.ForbiddenCode("AUTH_STATE_INVALID", "Login state changed")
	}
	if err != nil {
		return domain.Login{}, err
	}
	login.Generation = generation
	payload, err := json.Marshal(loginStatePayload{
		Provider:    login.Provider,
		Browser:     login.Browser,
		Fingerprint: login.Fingerprint,
		Verifier:    login.Verifier,
		Nonce:       login.Nonce,
		ReturnTo:    login.ReturnTo,
		Generation:  login.Generation,
	})
	if err != nil {
		return domain.Login{}, err
	}
	row := models.AuthState{
		StateHash: stateHash,
		Kind:      "login",
		Payload:   payload,
		ExpiresAt: login.Expires,
		Consumed:  login.Consumed,
	}
	if _, err = tx.orm.NewInsert().Model(&row).Returning("NULL").Exec(ctx); err != nil {
		return domain.Login{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return domain.Login{}, err
	}
	return login, nil
}

type emailSendLock struct{ scope, hash string }

// beginEmailLogin serializes the email, browser and IP checks on small hashed
// lock rows, then advances the browser generation and inserts the challenge in
// that transaction. This closes the count-then-insert race without storing raw
// email addresses or client IPs in the lock table.
func (s *Store) BeginEmailLogin(ctx context.Context, browserHash string, expected domain.Browser, challengeHash string, login domain.EmailLogin, window time.Duration, ipLimit int) (domain.EmailLogin, error) {
	tx, err := s.beginORMTransaction(ctx)
	if err != nil {
		return domain.EmailLogin{}, err
	}
	defer tx.Rollback(ctx)
	locks := []emailSendLock{
		{scope: "browser", hash: digest(browserHash)},
		{scope: "email", hash: digest(login.Email)},
		{scope: "ip", hash: digest(login.IP)},
	}
	sort.Slice(locks, func(i, j int) bool {
		if locks[i].scope == locks[j].scope {
			return locks[i].hash < locks[j].hash
		}
		return locks[i].scope < locks[j].scope
	})
	for _, lock := range locks {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lock.scope+":"+lock.hash); err != nil {
			return domain.EmailLogin{}, err
		}
	}
	since := now().Add(-window)
	fromIP, err := tx.orm.NewSelect().Model((*models.EmailLogin)(nil)).
		Where("ip = ?", login.IP).
		Where("sent_at >= ?", since).
		Count(ctx)
	if err != nil {
		return domain.EmailLogin{}, err
	}
	if fromIP >= int64(ipLimit) {
		return domain.EmailLogin{}, domain.Problem(429, "RATE_LIMITED", "Try again later")
	}
	recent, err := tx.orm.NewSelect().Model((*models.EmailLogin)(nil)).
		Where("sent_at >= ?", since).
		Where("(email = ? OR browser_hash = ?)", login.Email, browserHash).
		Exists(ctx)
	if err != nil {
		return domain.EmailLogin{}, err
	}
	if recent {
		return domain.EmailLogin{}, domain.Problem(429, "RATE_LIMITED", "Wait 60 seconds before requesting another code")
	}
	var generation int
	err = tx.orm.NewUpdate().Model((*models.Browser)(nil)).
		Set("generation = generation + 1").
		Set("expires_at = ?", now().Add(15*time.Minute)).
		Where("browser_hash = ?", browserHash).
		Where("generation = ?", expected.Generation).
		Where("csrf = ?", expected.CSRF).
		Where("expires_at > now()").
		Returning("generation").
		Scan(ctx, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.EmailLogin{}, domain.ForbiddenCode("AUTH_STATE_INVALID", "Login state changed")
	}
	if err != nil {
		return domain.EmailLogin{}, err
	}
	login.Generation = generation
	row := models.EmailLogin{
		ChallengeHash: challengeHash,
		Provider:      login.Provider,
		BrowserHash:   login.Browser,
		Fingerprint:   login.Fingerprint,
		Email:         login.Email,
		CodeHash:      login.CodeHash,
		ReturnTo:      login.ReturnTo,
		IP:            login.IP,
		Generation:    login.Generation,
		Attempts:      login.Attempts,
		SentAt:        login.Sent,
		ExpiresAt:     login.Expires,
		Consumed:      login.Consumed,
	}
	if _, err = tx.orm.NewInsert().Model(&row).Returning("NULL").Exec(ctx); err != nil {
		return domain.EmailLogin{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return domain.EmailLogin{}, err
	}
	return login, nil
}

func (s *Store) LoginState(ctx context.Context, hash string) (domain.Login, bool, error) {
	var row models.AuthState
	err := s.orm.NewSelect().Model(&row).Where("state_hash = ?", hash).Where("kind = ?", "login").Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Login{}, false, nil
	}
	if err != nil {
		return domain.Login{}, false, err
	}
	var payload loginStatePayload
	if err := json.Unmarshal(row.Payload, &payload); err != nil {
		return domain.Login{}, false, err
	}
	return domain.Login{Provider: payload.Provider, Browser: payload.Browser, Fingerprint: payload.Fingerprint, Verifier: payload.Verifier, Nonce: payload.Nonce, ReturnTo: payload.ReturnTo, Generation: payload.Generation, Expires: row.ExpiresAt, Consumed: row.Consumed}, true, nil
}

// consumeLoginState marks a login transaction used. The conditional update is
// what makes a replayed callback lose: rows affected is 0 when it was taken.
func (s *Store) ConsumeLoginState(ctx context.Context, hash string) (bool, error) {
	result, err := s.orm.NewUpdate().Model((*models.AuthState)(nil)).
		Set("consumed = TRUE").
		Where("state_hash = ?", hash).
		Where("kind = 'login'").
		Where("consumed = FALSE").
		Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) EmailLogin(ctx context.Context, hash string) (domain.EmailLogin, bool, error) {
	var row models.EmailLogin
	err := s.orm.NewSelect().Model(&row).Where("challenge_hash = ?", hash).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.EmailLogin{}, false, nil
	}
	if err != nil {
		return domain.EmailLogin{}, false, err
	}
	return domain.EmailLogin{Provider: row.Provider, Browser: row.BrowserHash, Fingerprint: row.Fingerprint, Email: row.Email, CodeHash: row.CodeHash, ReturnTo: row.ReturnTo, IP: row.IP, Generation: row.Generation, Attempts: row.Attempts, Sent: row.SentAt, Expires: row.ExpiresAt, Consumed: row.Consumed}, true, nil
}

// invalidateEmailLogin makes a challenge unusable while retaining it for the
// send cooldown. It is used when delivery fails after the row was inserted.
func (s *Store) InvalidateEmailLogin(ctx context.Context, hash string) error {
	_, err := s.orm.NewUpdate().Model((*models.EmailLogin)(nil)).
		Set("consumed = TRUE").
		Where("challenge_hash = ? AND consumed = FALSE", hash).
		Exec(ctx)
	return err
}

// failEmailLogin counts a failed verification attempt only while the
// challenge is live. The conditional update prevents concurrent requests from
// losing increments or exceeding the attempt budget with stale snapshots.
func (s *Store) FailEmailLogin(ctx context.Context, hash string) (bool, error) {
	result, err := s.orm.NewUpdate().Model((*models.EmailLogin)(nil)).
		Set("attempts = attempts + 1").
		Where("challenge_hash = ?", hash).
		Where("consumed = FALSE").
		Where("attempts < 5").
		Where("expires_at > now()").
		Exec(ctx)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}
