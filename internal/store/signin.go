package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	sessionLifetime = 90 * 24 * time.Hour
	sessionRenewal  = 24 * time.Hour

	setupCodeLength = 8
	validSetupCode  = "password_hash IS NULL AND setup_code_hash = ?"
)

// ErrSetupCode identifies a setup code that is wrong, replaced or already used.
var ErrSetupCode = errors.New("wrong setup code")

// InstanceID returns the database's random identifier. Copies share the same ID.
func (s *Store) InstanceID(ctx context.Context) (string, error) {
	var id string
	if err := s.db.QueryRowContext(ctx, "SELECT instance_id FROM sign_in").Scan(&id); err != nil {
		return "", fmt.Errorf("store: instance ID: %w", err)
	}

	return id, nil
}

// PasswordHash returns the hash passed to [Store.SetPassword]. It wraps
// [ErrNotFound] if there is no password.
func (s *Store) PasswordHash(ctx context.Context) (string, error) {
	var hash string

	err := s.db.QueryRowContext(ctx, "SELECT password_hash FROM sign_in WHERE password_hash IS NOT NULL").Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}

	if err != nil {
		return "", fmt.Errorf("store: password hash: %w", err)
	}

	return hash, nil
}

// NewSetupCode replaces any previous setup code and returns the new one.
// It returns an empty string if a password is already set.
func (s *Store) NewSetupCode(ctx context.Context) (string, error) {
	code := rand.Text()[:setupCodeLength]

	err := execOne(ctx, s.db, "UPDATE sign_in SET setup_code_hash = ? WHERE password_hash IS NULL", hashSecret(code))
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("store: new setup code: %w", err)
	}

	return code, nil
}

// CheckSetupCode wraps [ErrSetupCode] if [Store.SetPassword] would reject code.
func (s *Store) CheckSetupCode(ctx context.Context, code string) error {
	var ok bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM sign_in WHERE "+validSetupCode+")",
		hashSetupCode(code)).Scan(&ok)
	if err == nil && !ok {
		err = ErrSetupCode
	}

	if err != nil {
		return fmt.Errorf("store: check setup code: %w", err)
	}

	return nil
}

// SetPassword stores the hash of the first password and uses up the setup code.
// It ignores case, spaces and punctuation in code, and wraps [ErrSetupCode] if
// the code is wrong or there is already a password.
func (s *Store) SetPassword(ctx context.Context, code, passwordHash string) error {
	err := execOne(ctx, s.db,
		"UPDATE sign_in SET password_hash = ?, setup_code_hash = NULL WHERE "+validSetupCode,
		passwordHash, hashSetupCode(code))
	if errors.Is(err, ErrNotFound) {
		err = ErrSetupCode
	}

	if err != nil {
		return fmt.Errorf("store: set password: %w", err)
	}

	return nil
}

// ResetPassword removes the password, ends every session and returns a new
// setup code.
func (s *Store) ResetPassword(ctx context.Context) (string, error) {
	code := rand.Text()[:setupCodeLength]

	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM session"); err != nil {
			return err
		}

		return execOne(ctx, tx, "UPDATE sign_in SET password_hash = NULL, setup_code_hash = ?", hashSecret(code))
	})
	if err != nil {
		return "", fmt.Errorf("store: reset password: %w", err)
	}

	return code, nil
}

// CreateSession returns a new session token. It wraps [ErrNotFound] if
// passwordHash no longer matches the stored hash.
func (s *Store) CreateSession(ctx context.Context, passwordHash string) (string, error) {
	token := rand.Text()

	err := execOne(ctx, s.db,
		"INSERT INTO session (token_hash, expires_at) SELECT ?, ? FROM sign_in WHERE password_hash = ?",
		hashSecret(token), time.Now().Add(sessionLifetime).UnixMilli(), passwordHash)
	if err != nil {
		return "", fmt.Errorf("store: create session: %w", err)
	}

	return token, nil
}

// UseSession reports whether token belongs to a current session. Sessions end 90
// days after their last recorded use, and uses are recorded at most once a day.
func (s *Store) UseSession(ctx context.Context, token string) (bool, error) {
	now := time.Now()
	hash := hashSecret(token)

	var expires int64

	err := s.db.QueryRowContext(ctx, "SELECT expires_at FROM session WHERE token_hash = ? AND expires_at > ?",
		hash, now.UnixMilli()).Scan(&expires)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("store: use session: %w", err)
	}

	renewed := now.Add(sessionLifetime)
	if renewed.Sub(fromMillis(expires)) < sessionRenewal {
		return true, nil
	}

	if _, err := s.db.ExecContext(ctx, "UPDATE session SET expires_at = ? WHERE token_hash = ?", renewed.UnixMilli(), hash); err != nil {
		return false, fmt.Errorf("store: use session: %w", err)
	}

	return true, nil
}

// DeleteSession ends the session with the given token, if there is one.
func (s *Store) DeleteSession(ctx context.Context, token string) error {
	if _, err := s.db.ExecContext(ctx, "DELETE FROM session WHERE token_hash = ?", hashSecret(token)); err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}

	return nil
}

func hashSetupCode(code string) []byte {
	return hashSecret(strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}

		return -1
	}, strings.ToUpper(code)))
}

func hashSecret(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}
