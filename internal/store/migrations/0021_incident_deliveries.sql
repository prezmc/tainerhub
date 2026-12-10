-- What became of each message about an incident, per channel: sent, failed
-- (with the error) or skipped (with why: below the channel's level, the
-- channel off, recoveries off). The alert's page shows it, so "did this
-- reach my phone?" has an answer.
CREATE TABLE incident_deliveries (
    id           bigserial PRIMARY KEY,
    incident_id  bigint      NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    channel_id   uuid        REFERENCES notification_channels(id) ON DELETE SET NULL,
    channel_name text        NOT NULL DEFAULT '',
    channel_kind text        NOT NULL DEFAULT '',
    event        text        NOT NULL, -- problem, recovery or info
    at           timestamptz NOT NULL DEFAULT now(),
    outcome      text        NOT NULL CHECK (outcome IN ('sent', 'failed', 'skipped')),
    reason       text        NOT NULL DEFAULT '' -- the error, or why it was skipped
);
CREATE INDEX incident_deliveries_incident ON incident_deliveries (incident_id, at);
