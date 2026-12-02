-- A failed or interrupted move's note stays on the stack or container until
-- someone dismisses it.
ALTER TABLE stack_moves ADD COLUMN dismissed_at timestamptz;
