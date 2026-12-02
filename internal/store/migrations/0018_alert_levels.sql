-- Alert levels: each incident has one (info, warning, error, critical), and
-- each channel sends only those at or above its minimum.
ALTER TABLE incidents ADD COLUMN level text NOT NULL DEFAULT 'warning';
UPDATE incidents SET level = 'info' WHERE severity = 'info';
UPDATE incidents SET level = 'critical' WHERE rule IN ('offline', 'diskLow');
UPDATE incidents SET level = 'error' WHERE rule IN ('restartLoop', 'unhealthy', 'stopped', 'updateFailed', 'moveFailed');

-- New channels start at warning; existing ones keep getting what they got,
-- including the automatic-update notices if those were switched on.
ALTER TABLE notification_channels ADD COLUMN min_level text NOT NULL DEFAULT 'warning';
UPDATE notification_channels SET min_level = 'info'
 WHERE EXISTS (SELECT 1 FROM settings WHERE key = 'alerts' AND value LIKE '%"updateApplied":{"on":true%');
