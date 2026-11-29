-- Trends: a small time series per host (container = '') and per container
-- (by name: IDs change every time a container is recreated). Built from
-- the snapshots agents already send, never from extra Docker calls.
-- level 0: 5-minute points, kept 2 days
-- level 1: hourly points, kept 30 days
-- level 2: daily points, kept a year
-- Each point averages what arrived in its period (cpu, mem), keeps the
-- peaks (cpu_max, mem_max) and the latest disk figure. NULL: not known.
CREATE TABLE trend_points (
    level      smallint    NOT NULL,
    host_id    uuid        NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    container  text        NOT NULL DEFAULT '',
    at         timestamptz NOT NULL, -- start of the period
    cpu        real,   -- host: share of all cores busy, 0-100; container: % of one core
    cpu_max    real,
    mem        bigint, -- bytes in use
    mem_max    bigint,
    mem_total  bigint, -- host: its memory; container: its limit, if it has one
    disk       bigint, -- host: used on the stacks folder's disk; container: its storage
    disk_total bigint, -- host: that disk's size
    samples    integer NOT NULL DEFAULT 1,
    PRIMARY KEY (level, host_id, container, at)
);

-- Alerts: one row per incident (a problem from when it starts until it
-- clears), or a notice that's over as soon as it happens (severity info).
CREATE TABLE incidents (
    id          bigserial PRIMARY KEY,
    rule        text        NOT NULL,
    key         text        NOT NULL, -- rule/host/target: the same problem again has the same key
    severity    text        NOT NULL DEFAULT 'problem' CHECK (severity IN ('problem', 'info')),
    host_id     uuid REFERENCES hosts(id) ON DELETE CASCADE,
    host_name   text        NOT NULL DEFAULT '',
    target      text        NOT NULL DEFAULT '', -- container, stack or what was updated
    title       text        NOT NULL,
    detail      text        NOT NULL DEFAULT '',
    opened_at   timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    resolved_by text        NOT NULL DEFAULT '', -- '' cleared by itself; else who dismissed it, or why it closed
    reopened    integer     NOT NULL DEFAULT 0,  -- times it came back soon after clearing
    notified_at timestamptz                      -- last message sent about it starting
);
CREATE UNIQUE INDEX incidents_open_key ON incidents (key) WHERE resolved_at IS NULL;
CREATE INDEX incidents_opened ON incidents (opened_at DESC);

-- Where alerts are sent. url and token are encrypted like registry logins
-- (see regcred): they often carry a secret (Discord and Slack webhook URLs,
-- ntfy and Gotify tokens).
CREATE TABLE notification_channels (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name         text        NOT NULL,
    kind         text        NOT NULL, -- ntfy, gotify, discord, slack, apprise, json
    url          bytea       NOT NULL,
    token        bytea,
    target       text        NOT NULL DEFAULT '', -- the URL's scheme and host, to show
    recoveries   boolean     NOT NULL DEFAULT true,
    enabled      boolean     NOT NULL DEFAULT true,
    created_by   uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    last_sent_at timestamptz,
    last_error   text        NOT NULL DEFAULT ''
);
