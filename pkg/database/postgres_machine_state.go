package database

// machineStateMigrations add machines.admin_state. The console used to keep
// this state in the machine's "status" tag, which is read once, when the
// column is created: later the tag is an ordinary tag.
var machineStateMigrations = []string{
	`DO $$
	BEGIN
		IF NOT EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'machines' AND column_name = 'admin_state') THEN
			ALTER TABLE machines ADD COLUMN admin_state VARCHAR(20) NOT NULL DEFAULT 'active';
			UPDATE machines SET admin_state = tags->>'status', is_active = FALSE
				WHERE jsonb_typeof(tags) = 'object' AND tags->>'status' IN ('paused', 'revoked', 'archived');
		END IF;
	END $$`,
}
