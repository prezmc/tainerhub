package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---------------- incidents (see migration 0016) ----------------

// Incident is a problem from when it starts until it clears, or a notice
// (Severity "info") that is over as soon as it happens.
type Incident struct {
	ID         int64      `json:"id"`
	Rule       string     `json:"rule"`
	Key        string     `json:"-"`
	Severity   string     `json:"severity"` // "problem" (open until it clears) or "info" (a notice)
	Level      string     `json:"level"`    // info, warning, error or critical
	HostID     string     `json:"hostId,omitempty"`
	Host       string     `json:"host,omitempty"`
	Target     string     `json:"target,omitempty"`
	Title      string     `json:"title"`
	Detail     string     `json:"detail,omitempty"`
	OpenedAt   time.Time  `json:"openedAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
	ResolvedAt *time.Time `json:"resolvedAt"`
	ResolvedBy string     `json:"resolvedBy,omitempty"`
	Reopened   int        `json:"reopened,omitempty"`
	NotifiedAt *time.Time `json:"-"`
}

const incidentCols = `id, rule, key, severity, level, COALESCE(host_id::text, ''), host_name, target, title, detail, opened_at, updated_at, resolved_at, resolved_by, reopened, notified_at`

func scanIncident(row pgx.Row) (Incident, error) {
	var i Incident
	err := row.Scan(&i.ID, &i.Rule, &i.Key, &i.Severity, &i.Level, &i.HostID, &i.Host, &i.Target, &i.Title, &i.Detail,
		&i.OpenedAt, &i.UpdatedAt, &i.ResolvedAt, &i.ResolvedBy, &i.Reopened, &i.NotifiedAt)
	return i, notFound(err)
}

func (s *Store) queryIncidents(ctx context.Context, sql string, args ...any) ([]Incident, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Incident
	for rows.Next() {
		i, err := scanIncident(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// SaveIncident inserts a new incident (ID 0, setting its ID) or updates
// one. A host deleted meanwhile leaves the incident without a host.
func (s *Store) SaveIncident(ctx context.Context, i *Incident) error {
	if i.ID == 0 {
		return s.db.QueryRow(ctx, `INSERT INTO incidents (rule, key, severity, host_id, host_name, target, title, detail, opened_at, updated_at, resolved_at, resolved_by, reopened, notified_at, level)
			VALUES ($1, $2, $3, (SELECT id FROM hosts WHERE id = NULLIF($4, '')::uuid), $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15) RETURNING id`,
			i.Rule, i.Key, i.Severity, i.HostID, i.Host, i.Target, i.Title, i.Detail, i.OpenedAt, i.UpdatedAt, i.ResolvedAt, i.ResolvedBy, i.Reopened, i.NotifiedAt, i.Level).Scan(&i.ID)
	}
	_, err := s.db.Exec(ctx, `UPDATE incidents SET title = $2, detail = $3, updated_at = $4, resolved_at = $5, resolved_by = $6, reopened = $7, notified_at = $8, host_name = $9, level = $10
		WHERE id = $1`, i.ID, i.Title, i.Detail, i.UpdatedAt, i.ResolvedAt, i.ResolvedBy, i.Reopened, i.NotifiedAt, i.Host, i.Level)
	return err
}

// OpenIncidents returns the incidents that haven't cleared, plus those that
// cleared since a time (a problem that comes back soon after reopens the
// same incident).
func (s *Store) OpenIncidents(ctx context.Context, clearedSince time.Time) ([]Incident, error) {
	return s.queryIncidents(ctx, `SELECT `+incidentCols+` FROM incidents
		WHERE severity = 'problem' AND (resolved_at IS NULL OR resolved_at >= $1) ORDER BY opened_at`, clearedSince)
}

// ListIncidents returns the newest incidents first: the open ones, then
// the rest, up to limit. hosts limits it to those hosts (nil: all).
func (s *Store) ListIncidents(ctx context.Context, limit int, scoped bool, hosts []string) ([]Incident, error) {
	return s.queryIncidents(ctx, `SELECT `+incidentCols+` FROM incidents
		WHERE (NOT $2 OR host_id = ANY($3::uuid[]))
		ORDER BY (resolved_at IS NULL) DESC, opened_at DESC LIMIT $1`, limit, scoped, hosts)
}

func (s *Store) GetIncident(ctx context.Context, id int64) (Incident, error) {
	return scanIncident(s.db.QueryRow(ctx, `SELECT `+incidentCols+` FROM incidents WHERE id = $1`, id))
}

// PurgeIncidents deletes incidents that ended before a time.
func (s *Store) PurgeIncidents(ctx context.Context, before time.Time) (int64, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM incidents WHERE resolved_at < $1`, before)
	return tag.RowsAffected(), err
}

// ---------------- notification channels ----------------

// NotifyChannel is somewhere alerts are sent. URL and Token are sealed
// (see regcred) and never leave the hub.
type NotifyChannel struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	URL        []byte     `json:"-"`
	Token      []byte     `json:"-"`
	Target     string     `json:"target"`
	Recoveries bool       `json:"recoveries"`
	Enabled    bool       `json:"enabled"`
	MinLevel   string     `json:"minLevel"` // sends incidents at or above this level
	CreatedBy  string     `json:"createdBy,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
	LastSentAt *time.Time `json:"lastSentAt"`
	LastError  string     `json:"lastError,omitempty"`
}

const channelCols = `c.id::text, c.name, c.kind, c.url, c.token, c.target, c.recoveries, c.enabled, c.min_level, COALESCE(u.username, ''), c.created_at, c.updated_at, c.last_sent_at, c.last_error`
const channelFrom = ` FROM notification_channels c LEFT JOIN users u ON u.id = c.created_by`

func scanChannel(row pgx.Row) (NotifyChannel, error) {
	var c NotifyChannel
	err := row.Scan(&c.ID, &c.Name, &c.Kind, &c.URL, &c.Token, &c.Target, &c.Recoveries, &c.Enabled, &c.MinLevel, &c.CreatedBy,
		&c.CreatedAt, &c.UpdatedAt, &c.LastSentAt, &c.LastError)
	return c, notFound(err)
}

func (s *Store) ListChannels(ctx context.Context) ([]NotifyChannel, error) {
	rows, err := s.db.Query(ctx, `SELECT `+channelCols+channelFrom+` ORDER BY c.created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotifyChannel
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetChannel(ctx context.Context, id string) (NotifyChannel, error) {
	return scanChannel(s.db.QueryRow(ctx, `SELECT `+channelCols+channelFrom+` WHERE c.id = $1::uuid`, id))
}

func (s *Store) CreateChannel(ctx context.Context, c NotifyChannel, createdBy string) (NotifyChannel, error) {
	var id string
	// The caller may choose the ID: secrets are sealed to it.
	err := s.db.QueryRow(ctx, `INSERT INTO notification_channels (id, name, kind, url, token, target, recoveries, enabled, created_by, min_level)
		VALUES (COALESCE(NULLIF($9, '')::uuid, gen_random_uuid()), $1, $2, $3, $4, $5, $6, $7, NULLIF($8, '')::uuid, COALESCE(NULLIF($10, ''), 'warning')) RETURNING id::text`,
		c.Name, c.Kind, c.URL, c.Token, c.Target, c.Recoveries, c.Enabled, createdBy, c.ID, c.MinLevel).Scan(&id)
	if err != nil {
		return NotifyChannel{}, err
	}
	return s.GetChannel(ctx, id)
}

// UpdateChannel saves a channel's settings. url and token are replaced
// only when not nil; clearToken removes the token.
func (s *Store) UpdateChannel(ctx context.Context, c NotifyChannel, clearToken bool) (NotifyChannel, error) {
	tag, err := s.db.Exec(ctx, `UPDATE notification_channels SET name = $2, kind = $3, url = COALESCE($4, url),
		token = CASE WHEN $8 THEN NULL ELSE COALESCE($5, token) END, target = $6, recoveries = $7, enabled = $9, min_level = COALESCE(NULLIF($10, ''), min_level), updated_at = now()
		WHERE id = $1::uuid`, c.ID, c.Name, c.Kind, c.URL, c.Token, c.Target, c.Recoveries, clearToken, c.Enabled, c.MinLevel)
	if err != nil {
		return NotifyChannel{}, err
	}
	if tag.RowsAffected() == 0 {
		return NotifyChannel{}, ErrNotFound
	}
	return s.GetChannel(ctx, c.ID)
}

// DeleteChannel removes a channel and returns its name.
func (s *Store) DeleteChannel(ctx context.Context, id string) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `DELETE FROM notification_channels WHERE id = $1::uuid RETURNING name`, id).Scan(&name)
	return name, notFound(err)
}

// ChannelSent records a delivery attempt's outcome ("" for success).
func (s *Store) ChannelSent(ctx context.Context, id string, at time.Time, errText string) error {
	_, err := s.db.Exec(ctx, `UPDATE notification_channels SET last_error = $3,
		last_sent_at = CASE WHEN $3 = '' THEN $2 ELSE last_sent_at END WHERE id = $1::uuid`, id, at, errText)
	return err
}

// ---------------- deliveries (see migration 0021) ----------------

// Delivery is what became of one message about an incident on one channel.
type Delivery struct {
	IncidentID  int64     `json:"-"`
	ChannelID   string    `json:"channelId,omitempty"`
	ChannelName string    `json:"channel"`
	ChannelKind string    `json:"kind"`
	Event       string    `json:"event"` // problem, recovery or info
	At          time.Time `json:"at"`
	Outcome     string    `json:"outcome"` // sent, failed or skipped
	Reason      string    `json:"reason,omitempty"`
}

// AddDelivery records a delivery. A channel deleted meanwhile is kept by
// name only.
func (s *Store) AddDelivery(ctx context.Context, d Delivery) error {
	_, err := s.db.Exec(ctx, `INSERT INTO incident_deliveries (incident_id, channel_id, channel_name, channel_kind, event, at, outcome, reason)
		SELECT $1, (SELECT id FROM notification_channels WHERE id = NULLIF($2, '')::uuid), $3, $4, $5, $6, $7, $8
		WHERE EXISTS (SELECT 1 FROM incidents WHERE id = $1)`,
		d.IncidentID, d.ChannelID, d.ChannelName, d.ChannelKind, d.Event, d.At, d.Outcome, d.Reason)
	return err
}

// IncidentDeliveries lists an incident's deliveries, oldest first.
func (s *Store) IncidentDeliveries(ctx context.Context, id int64) ([]Delivery, error) {
	rows, err := s.db.Query(ctx, `SELECT incident_id, COALESCE(channel_id::text, ''), channel_name, channel_kind, event, at, outcome, reason
		FROM incident_deliveries WHERE incident_id = $1 ORDER BY at, id LIMIT 500`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Delivery{}
	for rows.Next() {
		var d Delivery
		if err := rows.Scan(&d.IncidentID, &d.ChannelID, &d.ChannelName, &d.ChannelKind, &d.Event, &d.At, &d.Outcome, &d.Reason); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
