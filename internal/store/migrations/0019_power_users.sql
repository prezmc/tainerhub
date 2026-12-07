-- Power users: create their own stacks (New container, New stack) and
-- manage only those. See internal/api/owner.go.
ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('owner', 'admin', 'operator', 'power', 'viewer'));
ALTER TABLE invites DROP CONSTRAINT invites_role_check;
ALTER TABLE invites ADD CONSTRAINT invites_role_check CHECK (role IN ('admin', 'operator', 'power', 'viewer'));
ALTER TABLE api_tokens DROP CONSTRAINT api_tokens_role_check;
ALTER TABLE api_tokens ADD CONSTRAINT api_tokens_role_check CHECK (role IN ('viewer', 'power', 'operator', 'admin', 'owner'));

-- Who created the stack. NULL for stacks from before this column and for
-- stacks whose creator was removed: only operators and admins manage those.
ALTER TABLE stacks ADD COLUMN owner_id uuid REFERENCES users ON DELETE SET NULL;
CREATE INDEX stacks_owner ON stacks (owner_id);
-- Restricted: a power user saved the current contents, so deploys go
-- through the agent's checks (wire.CheckRestricted). An admin saving the
-- stack clears it.
ALTER TABLE stacks ADD COLUMN restricted boolean NOT NULL DEFAULT false;
