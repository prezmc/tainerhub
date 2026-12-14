// Package store is TainerHub's Postgres persistence layer.
package store

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prezmc/tainerhub/internal/gateway"
	"github.com/prezmc/tainerhub/internal/wire"
)

//go:embed migrations/*.sql
var migrations embed.FS

var (
	ErrNotFound = gateway.ErrNotFound
	ErrConflict = errors.New("already exists")
	// ErrChanged: the row no longer matches what the caller checked (for
	// example a user's role changed between the check and the update).
	ErrChanged = errors.New("changed in the meantime")
)

type Store struct{ db *pgxpool.Pool }

// Open connects to Postgres, waiting up to 60s for it to come up (it usually
// starts alongside the hub in the same compose file).
func Open(ctx context.Context, url, password string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	if password != "" {
		cfg.ConnConfig.Password = password
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		err = pool.Ping(ctx)
		if err == nil {
			return &Store{db: pool}, nil
		}
		if isAuthError(err) { // retrying won't help
			pool.Close()
			return nil, fmt.Errorf("%w: %v", ErrAuth, err)
		}
		if time.Now().After(deadline) {
			pool.Close()
			return nil, fmt.Errorf("database not reachable: %w", err)
		}
		select {
		case <-ctx.Done():
			pool.Close()
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (s *Store) Close() { s.db.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.db.Ping(ctx) }

// Migrate applies embedded migrations in file-name order, once each.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		version := strings.TrimSuffix(strings.TrimPrefix(name, "migrations/"), ".sql")
		var exists bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, version).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		sqlText, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := s.db.Begin(ctx)
		if err != nil {
			return err
		}
		// No arguments: pgx uses the simple protocol, so multi-statement files work.
		if _, err := tx.Exec(ctx, string(sqlText)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("migration %s: %w", version, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, version); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func isUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

// ---------------- users ----------------

type User struct {
	ID          string    `json:"id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
	Role        string    `json:"role"`
	WebAuthnID  []byte    `json:"-"`
	CreatedAt   time.Time `json:"createdAt"`
	// PasswordHash is an encoded argon2id hash, or "" for no password.
	PasswordHash string `json:"-"`
	// Scoped: the user may only see and act on Hosts (their role applies
	// there only). Unscoped users (the default) reach every host.
	Scoped bool     `json:"scoped"`
	Hosts  []string `json:"hosts,omitempty"`
}

// CanSeeHost reports whether the user may see and act on the host.
func (u User) CanSeeHost(id string) bool {
	return !u.Scoped || slices.Contains(u.Hosts, id)
}

// userColsAs lists the user columns, each prefixed (e.g. "u.") for joins.
func userColsAs(p string) string {
	return p + `id::text, ` + p + `username, ` + p + `display_name, ` + p + `role, ` + p + `webauthn_id, ` + p + `created_at, ` + p + `password_hash, ` +
		p + `host_scope IS NOT NULL, coalesce(` + p + `host_scope::text[], '{}')`
}

var userCols = userColsAs("")

// userDest is where a row of userColsAs scans to.
func userDest(u *User) []any {
	return []any{&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.WebAuthnID, &u.CreatedAt, &u.PasswordHash, &u.Scoped, &u.Hosts}
}

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(userDest(&u)...)
	if !u.Scoped {
		u.Hosts = nil
	}
	return u, notFound(err)
}

// hostScope is the value stored for a scope: NULL for all hosts.
func hostScope(scoped bool, hosts []string) any {
	if !scoped {
		return nil
	}
	if hosts == nil {
		hosts = []string{}
	}
	return hosts
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) UserByID(ctx context.Context, id string) (User, error) {
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1::uuid`, id))
}

func (s *Store) UserByWebAuthnID(ctx context.Context, waID []byte) (User, error) {
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE webauthn_id = $1`, waID))
}

func (s *Store) UserByUsername(ctx context.Context, username string) (User, error) {
	// Case-insensitive. On an old install holding two names that differ only
	// in case, the exact spelling wins so each account stays reachable.
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE lower(username) = lower($1)
		ORDER BY username = $1 DESC, created_at LIMIT 1`, username))
}

// CreateFirstOwner creates the initial owner with recovery codes and either
// a passkey or a password (u.PasswordHash; pk nil). It fails with
// ErrConflict if any user already exists.
func (s *Store) CreateFirstOwner(ctx context.Context, u User, pk *Passkey, recoveryHashes [][]byte) (User, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `LOCK TABLE users IN EXCLUSIVE MODE`); err != nil {
		return User{}, err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
		return User{}, err
	}
	if n > 0 {
		return User{}, ErrConflict
	}
	created, err := scanUser(tx.QueryRow(ctx,
		`INSERT INTO users (username, display_name, role, webauthn_id, password_hash) VALUES ($1, $2, 'owner', $3, $4) RETURNING `+userCols,
		u.Username, u.DisplayName, u.WebAuthnID, u.PasswordHash))
	if err != nil {
		return User{}, err
	}
	if pk != nil {
		if _, err := tx.Exec(ctx, `INSERT INTO passkeys (id, user_id, name, credential) VALUES ($1, $2::uuid, $3, $4)`,
			pk.ID, created.ID, pk.Name, pk.Credential); err != nil {
			return User{}, err
		}
	}
	for _, h := range recoveryHashes {
		if _, err := tx.Exec(ctx, `INSERT INTO recovery_codes (user_id, code_hash) VALUES ($1::uuid, $2)`, created.ID, h); err != nil {
			return User{}, err
		}
	}
	return created, tx.Commit(ctx)
}

// ---------------- passkeys ----------------

type Passkey struct {
	ID         []byte     `json:"-"`
	UserID     string     `json:"-"`
	Name       string     `json:"name"`
	Credential []byte     `json:"-"` // JSON
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
}

func (s *Store) ListPasskeys(ctx context.Context, userID string) ([]Passkey, error) {
	rows, err := s.db.Query(ctx, `SELECT id, user_id::text, name, credential, created_at, last_used_at FROM passkeys WHERE user_id = $1::uuid ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Passkey
	for rows.Next() {
		var p Passkey
		if err := rows.Scan(&p.ID, &p.UserID, &p.Name, &p.Credential, &p.CreatedAt, &p.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) AddPasskey(ctx context.Context, p Passkey) error {
	_, err := s.db.Exec(ctx, `INSERT INTO passkeys (id, user_id, name, credential) VALUES ($1, $2::uuid, $3, $4)`, p.ID, p.UserID, p.Name, p.Credential)
	if isUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) UpdatePasskeyAfterLogin(ctx context.Context, id []byte, credential []byte) error {
	_, err := s.db.Exec(ctx, `UPDATE passkeys SET credential = $2, last_used_at = now() WHERE id = $1`, id, credential)
	return err
}

// HasPasskey reports whether the user has at least one passkey.
func (s *Store) HasPasskey(ctx context.Context, userID string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM passkeys WHERE user_id = $1::uuid)`, userID).Scan(&ok)
	return ok, err
}

// DeletePasskey removes a passkey unless it is the user's last way to sign
// in (their last passkey and they have no password).
func (s *Store) DeletePasskey(ctx context.Context, userID string, id []byte) error {
	tag, err := s.db.Exec(ctx, `
		DELETE FROM passkeys WHERE id = $2 AND user_id = $1::uuid
		AND ((SELECT count(*) FROM passkeys WHERE user_id = $1::uuid) > 1
		     OR (SELECT password_hash FROM users WHERE id = $1::uuid) <> '')`, userID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPasswordHash sets (or with "" removes) a user's password.
func (s *Store) SetPasswordHash(ctx context.Context, userID, hash string) error {
	tag, err := s.db.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, userID, hash)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ---------------- recovery codes ----------------

func (s *Store) UseRecoveryCode(ctx context.Context, userID string, hash []byte) (bool, error) {
	tag, err := s.db.Exec(ctx, `UPDATE recovery_codes SET used_at = now() WHERE user_id = $1::uuid AND code_hash = $2 AND used_at IS NULL`, userID, hash)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) ReplaceRecoveryCodes(ctx context.Context, userID string, hashes [][]byte) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `DELETE FROM recovery_codes WHERE user_id = $1::uuid`, userID); err != nil {
		return err
	}
	for _, h := range hashes {
		if _, err := tx.Exec(ctx, `INSERT INTO recovery_codes (user_id, code_hash) VALUES ($1::uuid, $2)`, userID, h); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) CountRecoveryCodes(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM recovery_codes WHERE user_id = $1::uuid AND used_at IS NULL`, userID).Scan(&n)
	return n, err
}

// ---------------- sessions ----------------

type Session struct {
	UserID     string
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
}

func (s *Store) CreateSession(ctx context.Context, tokenHash []byte, userID string, expires time.Time, ip, ua string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at, ip, user_agent) VALUES ($1, $2::uuid, $3, $4, $5)`,
		tokenHash, userID, expires, ip, ua)
	return err
}

func (s *Store) GetSession(ctx context.Context, tokenHash []byte) (Session, error) {
	var ss Session
	err := s.db.QueryRow(ctx, `SELECT user_id::text, created_at, last_seen_at, expires_at FROM sessions WHERE token_hash = $1`, tokenHash).
		Scan(&ss.UserID, &ss.CreatedAt, &ss.LastSeenAt, &ss.ExpiresAt)
	return ss, notFound(err)
}

// SessionUser loads a session and its user in one query: it runs on every
// API request, so this halves the database round trips of the old
// GetSession + UserByID pair.
func (s *Store) SessionUser(ctx context.Context, tokenHash []byte) (Session, User, error) {
	var ss Session
	var u User
	err := s.db.QueryRow(ctx, `SELECT s.user_id::text, s.created_at, s.last_seen_at, s.expires_at, `+userColsAs("u.")+`
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = $1`, tokenHash).
		Scan(append([]any{&ss.UserID, &ss.CreatedAt, &ss.LastSeenAt, &ss.ExpiresAt}, userDest(&u)...)...)
	if !u.Scoped {
		u.Hosts = nil
	}
	return ss, u, notFound(err)
}

func (s *Store) TouchSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.db.Exec(ctx, `UPDATE sessions SET last_seen_at = now() WHERE token_hash = $1`, tokenHash)
	return err
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash)
	return err
}

// DeleteOtherSessions signs a user out everywhere except the session whose
// token hash is keep, and returns how many sessions it ended.
func (s *Store) DeleteOtherSessions(ctx context.Context, userID string, keep []byte) (int64, error) {
	if keep == nil {
		keep = []byte{} // nil would be NULL, and "<> NULL" matches nothing
	}
	tag, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1::uuid AND token_hash <> $2`, userID, keep)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// SetPasswordAndRevoke sets a user's password and ends their other sessions
// in one transaction, so a new password always shuts out old sign-ins.
func (s *Store) SetPasswordAndRevoke(ctx context.Context, userID, hash string, keep []byte) error {
	if keep == nil {
		keep = []byte{} // nil would be NULL, and "<> NULL" matches nothing
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	tag, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, userID, hash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1::uuid AND token_hash <> $2`, userID, keep); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) PurgeSessions(ctx context.Context, idleCutoff time.Time) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now() OR last_seen_at < $1`, idleCutoff)
	return err
}

// ---------------- hosts ----------------

type Host struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	CreatedAt  time.Time       `json:"createdAt"`
	EnrolledAt *time.Time      `json:"enrolledAt"`
	LastSeenAt *time.Time      `json:"lastSeenAt"`
	Info       json.RawMessage `json:"info"`
}

const hostCols = `id::text, name, created_at, enrolled_at, last_seen_at, info`

func scanHost(row pgx.Row) (Host, error) {
	var h Host
	var info []byte
	err := row.Scan(&h.ID, &h.Name, &h.CreatedAt, &h.EnrolledAt, &h.LastSeenAt, &info)
	if len(info) > 0 {
		h.Info = info
	}
	return h, notFound(err)
}

func (s *Store) CreateHost(ctx context.Context, name string) (Host, error) {
	h, err := scanHost(s.db.QueryRow(ctx, `INSERT INTO hosts (name) VALUES ($1) RETURNING `+hostCols, name))
	if isUniqueViolation(err) {
		return Host{}, ErrConflict
	}
	return h, err
}

func (s *Store) GetHost(ctx context.Context, id string) (Host, error) {
	return scanHost(s.db.QueryRow(ctx, `SELECT `+hostCols+` FROM hosts WHERE id = $1::uuid`, id))
}

func (s *Store) ListHosts(ctx context.Context) ([]Host, error) {
	rows, err := s.db.Query(ctx, `SELECT `+hostCols+` FROM hosts ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Host
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// DeleteHost removes a host; its certificate stops being accepted at once.
func (s *Store) DeleteHost(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM hosts WHERE id = $1::uuid`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateJoinToken replaces any unused token for the host.
func (s *Store) CreateJoinToken(ctx context.Context, id, hostID string, secretHash []byte, expires time.Time) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `DELETE FROM join_tokens WHERE host_id = $1::uuid AND used_at IS NULL`, hostID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO join_tokens (id, host_id, secret_hash, expires_at) VALUES ($1, $2::uuid, $3, $4)`,
		id, hostID, secretHash, expires); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ---- gateway.Store ----

func (s *Store) GetJoinToken(ctx context.Context, id string) (gateway.JoinTokenRecord, error) {
	var r gateway.JoinTokenRecord
	var used *time.Time
	err := s.db.QueryRow(ctx, `SELECT id, host_id::text, secret_hash, expires_at, used_at FROM join_tokens WHERE id = $1`, id).
		Scan(&r.ID, &r.HostID, &r.SecretHash, &r.ExpiresAt, &used)
	r.Used = used != nil
	return r, notFound(err)
}

func (s *Store) CompleteEnrollment(ctx context.Context, tokenID, hostID, certSerial string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	tag, err := tx.Exec(ctx, `UPDATE join_tokens SET used_at = now() WHERE id = $1 AND host_id = $2::uuid AND used_at IS NULL AND expires_at > now()`, tokenID, hostID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("join token already used")
	}
	// A renewal still waiting for its agent is void too: the new enrollment
	// replaces every earlier certificate.
	if _, err := tx.Exec(ctx, `UPDATE hosts SET cert_serial = $2, pending_serial = NULL, enrolled_at = now() WHERE id = $1::uuid`, hostID, certSerial); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) GetHostCert(ctx context.Context, hostID string) (gateway.HostCert, error) {
	var hc gateway.HostCert
	err := s.db.QueryRow(ctx, `SELECT name, cert_serial, COALESCE(pending_serial, '') FROM hosts WHERE id = $1::uuid`, hostID).
		Scan(&hc.Name, &hc.CertSerial, &hc.PendingSerial)
	return hc, notFound(err)
}

// RenewHostCert records a renewed certificate's serial as the host's pending
// one, only if the host's serials are still those the gateway saw, so of two
// concurrent renewals exactly one wins. The current serial keeps working
// until PromoteHostCert, so a renewal whose reply was lost can be retried.
func (s *Store) RenewHostCert(ctx context.Context, hostID string, seen gateway.HostCert, newSerial string) error {
	if seen.CertSerial == "" || newSerial == "" { // an empty serial means not enrolled, never renewable
		return gateway.ErrSerialChanged
	}
	tag, err := s.db.Exec(ctx, `UPDATE hosts SET pending_serial = $4
		WHERE id = $1::uuid AND cert_serial = $2 AND pending_serial IS NOT DISTINCT FROM NULLIF($3, '')`,
		hostID, seen.CertSerial, seen.PendingSerial, newSerial)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return gateway.ErrSerialChanged
	}
	return nil
}

// PromoteHostCert makes the host's pending serial its current one, once its
// agent has connected with the new certificate. The old one stops working.
func (s *Store) PromoteHostCert(ctx context.Context, hostID, serial string) error {
	if serial == "" {
		return gateway.ErrSerialChanged
	}
	tag, err := s.db.Exec(ctx, `UPDATE hosts SET cert_serial = pending_serial, pending_serial = NULL
		WHERE id = $1::uuid AND pending_serial = $2`, hostID, serial)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return gateway.ErrSerialChanged
	}
	return nil
}

// RecordCertRenewal puts "agent certificate renewed" in the audit log.
func (s *Store) RecordCertRenewal(ctx context.Context, hostID, hostName, remoteIP string) error {
	return s.Audit(ctx, AuditEntry{Actor: "agent", Action: "host.cert_renewed", Target: hostName, IP: remoteIP})
}

var (
	_ gateway.EnrollmentRecorder  = (*Store)(nil)
	_ gateway.CertRenewalRecorder = (*Store)(nil)
)

// RecordEnrollment puts an agent enrollment in the audit log. Re-enrolling a
// host that already had a certificate gets its own action, since it also
// cuts off whatever held the previous certificate.
func (s *Store) RecordEnrollment(ctx context.Context, hostID, hostName, remoteIP string, reenrolled bool) error {
	e := AuditEntry{Actor: "agent", Action: "host.enrolled", Target: hostName, IP: remoteIP}
	if reenrolled {
		e.Action = "host.reenrolled"
		e.Detail, _ = json.Marshal(map[string]string{"note": "host re-enrolled — the previous agent certificate stopped working"})
	}
	return s.Audit(ctx, e)
}

func (s *Store) TouchHost(ctx context.Context, hostID string, hello *wire.Hello, at time.Time) error {
	if hello == nil {
		_, err := s.db.Exec(ctx, `UPDATE hosts SET last_seen_at = $2 WHERE id = $1::uuid`, hostID, at)
		return err
	}
	info, _ := json.Marshal(hello)
	_, err := s.db.Exec(ctx, `UPDATE hosts SET last_seen_at = $2, info = $3 WHERE id = $1::uuid`, hostID, at, info)
	return err
}

// ---------------- audit ----------------

type AuditEntry struct {
	ID     int64           `json:"id"`
	At     time.Time       `json:"at"`
	UserID *string         `json:"userId"`
	Actor  string          `json:"actor"`
	Action string          `json:"action"`
	Target string          `json:"target"`
	Detail json.RawMessage `json:"detail,omitempty"`
	IP     string          `json:"ip"`
	// HostIDs are the hosts the entry is about (see migration 0015).
	HostIDs []string `json:"-"`
}

func (s *Store) Audit(ctx context.Context, e AuditEntry) error {
	var detail []byte
	if len(e.Detail) > 0 {
		detail = e.Detail
	}
	var hosts any
	if len(e.HostIDs) > 0 {
		hosts = e.HostIDs
	}
	_, err := s.db.Exec(ctx, `INSERT INTO audit_log (user_id, actor, action, target, detail, ip, host_ids) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7::uuid[])`,
		e.UserID, e.Actor, e.Action, e.Target, detail, e.IP, hosts)
	return err
}

// PurgeAudit deletes audit entries older than before and reports how many.
// It works in small batches (found through the audit_log_at index) so a
// large backlog never holds one long lock on the table.
func (s *Store) PurgeAudit(ctx context.Context, before time.Time) (int64, error) {
	const batch = 5000
	var total int64
	for {
		tag, err := s.db.Exec(ctx, `DELETE FROM audit_log WHERE id IN (SELECT id FROM audit_log WHERE at < $1 LIMIT $2)`, before, batch)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < batch {
			return total, nil
		}
	}
}

// ListAudit returns the newest entries. For a user limited to some hosts
// (viewer.Scoped) it returns only their own actions and the entries about
// those hosts alone: one that also names another host (a move to it) stays
// hidden, as that host does everywhere else.
func (s *Store) ListAudit(ctx context.Context, limit int, viewer User) ([]AuditEntry, error) {
	q := `SELECT id, at, user_id::text, actor, action, target, detail, ip FROM audit_log ORDER BY at DESC LIMIT $1`
	args := []any{limit}
	if viewer.Scoped {
		q = `SELECT id, at, user_id::text, actor, action, target, detail, ip FROM audit_log
			WHERE user_id = $2::uuid OR (host_ids IS NOT NULL AND cardinality(host_ids) > 0 AND host_ids <@ $3::uuid[])
			ORDER BY at DESC LIMIT $1`
		args = append(args, viewer.ID, hostScope(true, viewer.Hosts))
	}
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var detail []byte
		if err := rows.Scan(&e.ID, &e.At, &e.UserID, &e.Actor, &e.Action, &e.Target, &detail, &e.IP); err != nil {
			return nil, err
		}
		if len(detail) > 0 {
			e.Detail = detail
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---------------- stacks ----------------

type Stack struct {
	ID           string      `json:"id"`
	HostID       string      `json:"hostId"`
	Name         string      `json:"name"`
	Compose      string      `json:"compose"`
	Env          string      `json:"env"`
	Files        []StackFile `json:"files"` // other files: Dockerfile, scripts, config
	CreatedAt    time.Time   `json:"createdAt"`
	UpdatedAt    time.Time   `json:"updatedAt"`
	UpdatedBy    string      `json:"updatedBy"`
	DeployedAt   *time.Time  `json:"deployedAt"`
	DeployedHash string      `json:"-"`
	// RolledBackTo is set while the stack runs a rollback: when the rollback
	// point it went back to was recorded.
	RolledBackTo *time.Time `json:"rolledBackTo,omitempty"`
	// OwnerID is the user who created the stack ("" for stacks from before
	// owners were recorded, or whose creator was removed); OwnerName is
	// their username. Power users manage only their own stacks.
	OwnerID   string `json:"ownerId,omitempty"`
	OwnerName string `json:"ownerName,omitempty"`
	// Restricted: a power user saved the current contents, so deploys go
	// through the agent's checks (wire.CheckRestricted).
	Restricted bool `json:"restricted,omitempty"`
}

// StackFile is one of a stack's extra files. Content is UTF-8 text.
type StackFile struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Executable bool   `json:"executable,omitempty"`
}

const stackCols = `id::text, host_id::text, name, compose, env, files, created_at, updated_at, updated_by, deployed_at, deployed_hash, rolled_back_to,
	coalesce(owner_id::text, ''), coalesce((SELECT username FROM users WHERE users.id = stacks.owner_id), ''), restricted`

func scanStack(row pgx.Row) (Stack, error) {
	var st Stack
	var files []byte
	err := row.Scan(&st.ID, &st.HostID, &st.Name, &st.Compose, &st.Env, &files, &st.CreatedAt, &st.UpdatedAt, &st.UpdatedBy, &st.DeployedAt, &st.DeployedHash, &st.RolledBackTo, &st.OwnerID, &st.OwnerName, &st.Restricted)
	if err == nil {
		err = json.Unmarshal(files, &st.Files)
	}
	if st.Files == nil {
		st.Files = []StackFile{}
	}
	return st, notFound(err)
}

// filesJSON is the files column's value; never null.
func filesJSON(files []StackFile) []byte {
	if files == nil {
		files = []StackFile{}
	}
	b, _ := json.Marshal(files)
	return b
}

func (s *Store) ListStacks(ctx context.Context) ([]Stack, error) {
	rows, err := s.db.Query(ctx, `SELECT `+stackCols+` FROM stacks ORDER BY name, host_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Stack
	for rows.Next() {
		st, err := scanStack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) GetStack(ctx context.Context, id string) (Stack, error) {
	return scanStack(s.db.QueryRow(ctx, `SELECT `+stackCols+` FROM stacks WHERE id = $1::uuid`, id))
}

// CreateStack returns ErrConflict if the host already has a stack with that name.
func (s *Store) CreateStack(ctx context.Context, st Stack) (Stack, error) {
	out, err := scanStack(s.db.QueryRow(ctx,
		`INSERT INTO stacks (host_id, name, compose, env, files, updated_by, owner_id, restricted)
		 VALUES ($1::uuid, $2, $3, $4, $6::jsonb, $5, nullif($7, '')::uuid, $8) RETURNING `+stackCols,
		st.HostID, st.Name, st.Compose, st.Env, st.UpdatedBy, filesJSON(st.Files), st.OwnerID, st.Restricted))
	if isUniqueViolation(err) {
		return Stack{}, ErrConflict
	}
	return out, err
}

// ErrStale means the stack changed since the caller loaded it.
var ErrStale = errors.New("stack was changed by someone else")

// UpdateStack saves new contents if the stack still has the updated_at the
// caller loaded (optimistic locking), so two editors can't silently
// overwrite each other. restricted says whether a power user saved it.
func (s *Store) UpdateStack(ctx context.Context, id, compose, env string, files []StackFile, by string, restricted bool, loadedAt time.Time) (Stack, error) {
	st, err := scanStack(s.db.QueryRow(ctx,
		`UPDATE stacks SET compose = $2, env = $3, files = $6::jsonb, updated_by = $4, updated_at = now(), restricted = $7
		 WHERE id = $1::uuid AND date_trunc('milliseconds', updated_at) = date_trunc('milliseconds', $5::timestamptz) RETURNING `+stackCols,
		id, compose, env, by, loadedAt, filesJSON(files), restricted))
	if errors.Is(err, ErrNotFound) {
		if _, gerr := s.GetStack(ctx, id); gerr == nil {
			return Stack{}, ErrStale
		}
	}
	return st, err
}

// MarkStackDeployed records a successful deploy of the contents with this hash.
func (s *Store) MarkStackDeployed(ctx context.Context, id, hash string) error {
	_, err := s.db.Exec(ctx, `UPDATE stacks SET deployed_at = now(), deployed_hash = $2 WHERE id = $1::uuid`, id, hash)
	return err
}

func (s *Store) DeleteStack(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM stacks WHERE id = $1::uuid`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// RenameStack changes a stack's name (its compose project name on the
// host). ErrConflict if the host has a stack of that name already.
func (s *Store) RenameStack(ctx context.Context, id, name string) error {
	tag, err := s.db.Exec(ctx, `UPDATE stacks SET name = $2 WHERE id = $1::uuid`, id, name)
	if isUniqueViolation(err) {
		return ErrConflict
	}
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// RenameHost changes a host's display name. ErrConflict if it's taken.
func (s *Store) RenameHost(ctx context.Context, id, name string) error {
	tag, err := s.db.Exec(ctx, `UPDATE hosts SET name = $2 WHERE id = $1::uuid`, id, name)
	if isUniqueViolation(err) {
		return ErrConflict
	}
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ---------------- users and invites ----------------

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.Query(ctx, `SELECT `+userCols+` FROM users ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// SetUserRole changes a user's role, but only if it is still expectRole (the
// role the caller checked permission against) and expectScoped (whether
// they're limited to some hosts, which also counts), so two admins acting at once
// can't slip a change past the rank check. Pending invites the user created
// for a role above their new one are revoked in the same transaction: a
// demoted admin's links must not still hand out admin. ErrNotFound if the
// user is gone, ErrChanged if their role moved on. The owner can't change.
func (s *Store) SetUserRole(ctx context.Context, id, expectRole string, expectScoped bool, role string, revokeInviteRoles []string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	tag, err := tx.Exec(ctx, `UPDATE users SET role = $3 WHERE id = $1::uuid AND role = $2 AND (host_scope IS NOT NULL) = $4 AND role <> 'owner'`, id, expectRole, role, expectScoped)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return s.missingOrChanged(ctx, tx, id)
	}
	if len(revokeInviteRoles) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM invites WHERE created_by = $1::uuid AND used_at IS NULL AND role = ANY($2)`, id, revokeInviteRoles); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// SetUserHosts limits a user to hosts (scoped) or gives them every host
// (!scoped), but only if their role and scope are still as the caller
// checked them, like SetUserRole.
// A user who becomes scoped loses the invites they created: only admins
// with access to every host may invite. The owner always has every host.
func (s *Store) SetUserHosts(ctx context.Context, id, expectRole string, expectScoped, scoped bool, hosts []string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	tag, err := tx.Exec(ctx, `UPDATE users SET host_scope = $3::uuid[] WHERE id = $1::uuid AND role = $2 AND (host_scope IS NOT NULL) = $4 AND role <> 'owner'`, id, expectRole, hostScope(scoped, hosts), expectScoped)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return s.missingOrChanged(ctx, tx, id)
	}
	if scoped {
		if _, err := tx.Exec(ctx, `DELETE FROM invites WHERE created_by = $1::uuid AND used_at IS NULL`, id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// DeleteUser removes a user with their sessions, passkeys and recovery codes
// (signing them out everywhere) and their unused invites, but only if their
// role is still expectRole and whether they're limited to some hosts is
// still expectScoped. ErrNotFound if the user is gone, ErrChanged if
// their role moved on. The owner can't be removed.
func (s *Store) DeleteUser(ctx context.Context, id, expectRole string, expectScoped bool) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// invites.created_by is ON DELETE SET NULL (kept for used invites'
	// history), so pending ones must go explicitly or they'd outlive the
	// person who vouched for them.
	if _, err := tx.Exec(ctx, `DELETE FROM invites WHERE created_by = $1::uuid AND used_at IS NULL`, id); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid AND role = $2 AND (host_scope IS NOT NULL) = $3 AND role <> 'owner'`, id, expectRole, expectScoped)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return s.missingOrChanged(ctx, tx, id)
	}
	return tx.Commit(ctx)
}

// missingOrChanged explains a conditional user update that matched no row.
func (s *Store) missingOrChanged(ctx context.Context, tx pgx.Tx, id string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return ErrChanged
}

type Invite struct {
	ID        string     `json:"id"`
	Role      string     `json:"role"`
	Scoped    bool       `json:"scoped"`          // the user it creates is limited to Hosts
	Hosts     []string   `json:"hosts,omitempty"` // host IDs
	Note      string     `json:"note"`
	CreatedBy string     `json:"createdBy"` // username
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt time.Time  `json:"expiresAt"`
	UsedAt    *time.Time `json:"usedAt"`
}

// CreateInvite saves an invite. scoped limits the user it creates to hosts.
func (s *Store) CreateInvite(ctx context.Context, tokenHash []byte, role, note, createdBy string, expires time.Time, scoped bool, hosts []string) (Invite, error) {
	var inv Invite
	err := s.db.QueryRow(ctx, `INSERT INTO invites (token_hash, role, note, created_by, expires_at, host_scope) VALUES ($1, $2, $3, $4::uuid, $5, $6::uuid[])
		RETURNING id::text, role, note, created_at, expires_at, host_scope IS NOT NULL, coalesce(host_scope::text[], '{}')`,
		tokenHash, role, note, createdBy, expires, hostScope(scoped, hosts)).
		Scan(&inv.ID, &inv.Role, &inv.Note, &inv.CreatedAt, &inv.ExpiresAt, &inv.Scoped, &inv.Hosts)
	if !inv.Scoped {
		inv.Hosts = nil
	}
	return inv, err
}

// PendingInvites lists unused, unexpired invites, newest first.
func (s *Store) PendingInvites(ctx context.Context) ([]Invite, error) {
	rows, err := s.db.Query(ctx, `SELECT i.id::text, i.role, i.note, coalesce(u.username, ''), i.created_at, i.expires_at, i.used_at,
		i.host_scope IS NOT NULL, coalesce(i.host_scope::text[], '{}')
		FROM invites i LEFT JOIN users u ON u.id = i.created_by
		WHERE i.used_at IS NULL AND i.expires_at > now() ORDER BY i.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		var inv Invite
		if err := rows.Scan(&inv.ID, &inv.Role, &inv.Note, &inv.CreatedBy, &inv.CreatedAt, &inv.ExpiresAt, &inv.UsedAt, &inv.Scoped, &inv.Hosts); err != nil {
			return nil, err
		}
		if !inv.Scoped {
			inv.Hosts = nil
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (s *Store) DeleteInvite(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM invites WHERE id = $1::uuid AND used_at IS NULL`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// InviteRole returns the role of a usable invite, or ErrNotFound.
func (s *Store) InviteRole(ctx context.Context, tokenHash []byte) (string, error) {
	var role string
	err := s.db.QueryRow(ctx, `SELECT role FROM invites WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()`, tokenHash).Scan(&role)
	return role, notFound(err)
}

// AcceptInvite creates the user an invite is for and marks the invite used,
// in one transaction, so a link works exactly once. ErrNotFound if the invite
// is unknown, used or expired; ErrConflict if the username is taken.
func (s *Store) AcceptInvite(ctx context.Context, tokenHash []byte, u User, recoveryHashes [][]byte) (User, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var inviteID, role string
	var scope []string // nil: every host
	err = tx.QueryRow(ctx, `SELECT id::text, role, host_scope::text[] FROM invites WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now() FOR UPDATE`, tokenHash).Scan(&inviteID, &role, &scope)
	if err != nil {
		return User{}, notFound(err)
	}
	// Names must differ in more than case. The unique index on lower(username)
	// normally enforces this; the lock and check cover installs where the
	// index couldn't be built (see migration 0006). Invites are rare, so
	// briefly serialising user creation costs nothing.
	if _, err := tx.Exec(ctx, `LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return User{}, err
	}
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE lower(username) = lower($1))`, u.Username).Scan(&taken); err != nil {
		return User{}, err
	}
	if taken {
		return User{}, ErrConflict
	}
	created, err := scanUser(tx.QueryRow(ctx,
		`INSERT INTO users (username, display_name, role, webauthn_id, password_hash, host_scope) VALUES ($1, $2, $3, $4, $5, $6::uuid[]) RETURNING `+userCols,
		u.Username, u.DisplayName, role, u.WebAuthnID, u.PasswordHash, hostScope(scope != nil, scope)))
	if isUniqueViolation(err) {
		return User{}, ErrConflict
	}
	if err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE invites SET used_at = now(), used_by = $2::uuid WHERE id = $1::uuid`, inviteID, created.ID); err != nil {
		return User{}, err
	}
	for _, h := range recoveryHashes {
		if _, err := tx.Exec(ctx, `INSERT INTO recovery_codes (user_id, code_hash) VALUES ($1::uuid, $2)`, created.ID, h); err != nil {
			return User{}, err
		}
	}
	return created, tx.Commit(ctx)
}

// ---------------- settings ----------------

// Setting returns a UI-changed setting, or "" if it isn't set.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1`, key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, value)
	return err
}

func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM settings WHERE key = $1`, key)
	return err
}

// ---------------- stack moves ----------------

// MoveLeftovers is data a move left on a host: the old copy after a
// successful move, or a partial copy a failed one couldn't remove.
type MoveLeftovers struct {
	HostID  string   `json:"host_id"`
	Volumes []string `json:"volumes,omitempty"`
	Dir     string   `json:"dir,omitempty"` // stack name whose folder is left, if any
	// Container is a container left on the host (container moves only).
	Container string `json:"container,omitempty"`
}

func (l *MoveLeftovers) Empty() bool {
	return l == nil || (len(l.Volumes) == 0 && l.Dir == "" && l.Container == "")
}

type StackMove struct {
	ID                 string         `json:"id"`
	Kind               string         `json:"kind"` // "stack" or "container"
	StackID            *string        `json:"stackId"`
	StackName          string         `json:"stackName"`
	FromHost           string         `json:"fromHost"`
	ToHost             string         `json:"toHost"`
	State              string         `json:"state"` // running, done, failed, interrupted
	Error              string         `json:"error,omitempty"`
	Bytes              int64          `json:"bytes"`
	Leftovers          *MoveLeftovers `json:"leftovers,omitempty"`
	LeftoversRemovedAt *time.Time     `json:"leftoversRemovedAt,omitempty"`
	DismissedAt        *time.Time     `json:"dismissedAt,omitempty"`
	StartedBy          string         `json:"startedBy"`
	StartedAt          time.Time      `json:"startedAt"`
	FinishedAt         *time.Time     `json:"finishedAt,omitempty"`
}

const moveCols = `id::text, kind, stack_id::text, stack_name, from_host::text, to_host::text, state, error, bytes, leftovers, leftovers_removed_at, dismissed_at, started_by, started_at, finished_at`

func scanMove(row pgx.Row) (StackMove, error) {
	var m StackMove
	var left []byte
	err := row.Scan(&m.ID, &m.Kind, &m.StackID, &m.StackName, &m.FromHost, &m.ToHost, &m.State, &m.Error, &m.Bytes, &left, &m.LeftoversRemovedAt, &m.DismissedAt, &m.StartedBy, &m.StartedAt, &m.FinishedAt)
	if err == nil && len(left) > 0 {
		m.Leftovers = &MoveLeftovers{}
		err = json.Unmarshal(left, m.Leftovers)
	}
	return m, notFound(err)
}

// StartMove records a move as running. ErrConflict if the stack is already
// being moved.
func (s *Store) StartMove(ctx context.Context, st Stack, toHost, by string) (StackMove, error) {
	m, err := scanMove(s.db.QueryRow(ctx,
		`INSERT INTO stack_moves (stack_id, stack_name, from_host, to_host, state, started_by)
		 VALUES ($1::uuid, $2, $3::uuid, $4::uuid, 'running', $5) RETURNING `+moveCols,
		st.ID, st.Name, st.HostID, toHost, by))
	if isUniqueViolation(err) {
		return StackMove{}, ErrConflict
	}
	return m, err
}

func leftoversJSON(l *MoveLeftovers) []byte {
	if l.Empty() {
		return nil
	}
	b, _ := json.Marshal(l)
	return b
}

// CommitMove makes the stack belong to its new host (deployed with the
// contents of hash) and records the move as done, in one transaction.
// ErrConflict if the new host already has a stack with this name.
func (s *Store) CommitMove(ctx context.Context, moveID, stackID, toHost, hash string, bytes int64, left *MoveLeftovers) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	// The new host runs the newest images, and the old host's rollback
	// points name images that aren't there.
	tag, err := tx.Exec(ctx, `UPDATE stacks SET host_id = $2::uuid, deployed_at = now(), deployed_hash = $3, rolled_back_to = NULL WHERE id = $1::uuid`, stackID, toHost, hash)
	if isUniqueViolation(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `DELETE FROM stack_rollback_points WHERE stack_id = $1::uuid`, stackID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE stack_moves SET state = 'done', bytes = $2, leftovers = $3, finished_at = now() WHERE id = $1::uuid`,
		moveID, bytes, leftoversJSON(left)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// FailMove records a move that didn't happen; left is anything it couldn't
// clean up.
func (s *Store) FailMove(ctx context.Context, moveID, errText string, bytes int64, left *MoveLeftovers) error {
	_, err := s.db.Exec(ctx,
		`UPDATE stack_moves SET state = 'failed', error = $2, bytes = $3, leftovers = $4, finished_at = now() WHERE id = $1::uuid`,
		moveID, errText, bytes, leftoversJSON(left))
	return err
}

// InterruptMoves marks moves still running when the hub stopped. Their stack
// may be stopped on its host and part-copied to the other.
func (s *Store) InterruptMoves(ctx context.Context) ([]StackMove, error) {
	rows, err := s.db.Query(ctx,
		`UPDATE stack_moves SET state = 'interrupted', error = 'the hub restarted during the move', finished_at = now() WHERE state = 'running' RETURNING `+moveCols)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StackMove
	for rows.Next() {
		m, err := scanMove(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) GetMove(ctx context.Context, id string) (StackMove, error) {
	return scanMove(s.db.QueryRow(ctx, `SELECT `+moveCols+` FROM stack_moves WHERE id = $1::uuid`, id))
}

// StackMoves lists a stack's moves, newest first.
func (s *Store) StackMoves(ctx context.Context, stackID string, limit int) ([]StackMove, error) {
	rows, err := s.db.Query(ctx, `SELECT `+moveCols+` FROM stack_moves WHERE stack_id = $1::uuid ORDER BY started_at DESC LIMIT $2`, stackID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StackMove
	for rows.Next() {
		m, err := scanMove(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// LeftoversRemoved records that a move's leftover data was deleted.
func (s *Store) LeftoversRemoved(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `UPDATE stack_moves SET leftovers_removed_at = now() WHERE id = $1::uuid`, id)
	return err
}

// DismissMove hides a finished move's note.
func (s *Store) DismissMove(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `UPDATE stack_moves SET dismissed_at = now() WHERE id = $1::uuid AND dismissed_at IS NULL`, id)
	return err
}

// StartContainerMove records a move of standalone container name as
// running. ErrConflict if it is already being moved.
func (s *Store) StartContainerMove(ctx context.Context, name, fromHost, toHost, by string) (StackMove, error) {
	m, err := scanMove(s.db.QueryRow(ctx,
		`INSERT INTO stack_moves (kind, stack_name, from_host, to_host, state, started_by)
		 VALUES ('container', $1, $2::uuid, $3::uuid, 'running', $4) RETURNING `+moveCols,
		name, fromHost, toHost, by))
	if isUniqueViolation(err) {
		return StackMove{}, ErrConflict
	}
	return m, err
}

// CommitContainerMove records a container move as done.
func (s *Store) CommitContainerMove(ctx context.Context, moveID string, bytes int64, left *MoveLeftovers) error {
	_, err := s.db.Exec(ctx,
		`UPDATE stack_moves SET state = 'done', bytes = $2, leftovers = $3, finished_at = now() WHERE id = $1::uuid`,
		moveID, bytes, leftoversJSON(left))
	return err
}

// ContainerMoves lists the latest container moves, newest first.
func (s *Store) ContainerMoves(ctx context.Context, limit int) ([]StackMove, error) {
	rows, err := s.db.Query(ctx, `SELECT `+moveCols+` FROM stack_moves WHERE kind = 'container' ORDER BY started_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StackMove{}
	for rows.Next() {
		m, err := scanMove(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetMoveLeftovers records where a running move has put data so far, so an
// interrupted move still says what to clean up.
func (s *Store) SetMoveLeftovers(ctx context.Context, id string, left *MoveLeftovers) error {
	_, err := s.db.Exec(ctx, `UPDATE stack_moves SET leftovers = $2 WHERE id = $1::uuid`, id, leftoversJSON(left))
	return err
}
