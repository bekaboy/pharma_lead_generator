-- 027: Channel templates for rich product posts.
-- One workspace can have multiple templates; built-in defaults are seeded.

CREATE TABLE IF NOT EXISTS channel_templates (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name            text NOT NULL,
    description     text,
    config          jsonb NOT NULL DEFAULT '{}',
    is_default      boolean NOT NULL DEFAULT false,
    created_by      bigint NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, name)
);

CREATE INDEX IF NOT EXISTS idx_channel_templates_workspace ON channel_templates(workspace_id);

-- Updated timestamp trigger
CREATE OR REPLACE FUNCTION update_channel_template_updated_at()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS trg_channel_templates_updated_at ON channel_templates;
CREATE TRIGGER trg_channel_templates_updated_at
    BEFORE UPDATE ON channel_templates
    FOR EACH ROW EXECUTE FUNCTION update_channel_template_updated_at();

-- Seed built-in templates for each workspace (idempotent)
-- These will be inserted when the workspace is created via application logic.
-- The migration only creates the table; seeding happens in code on workspace creation.