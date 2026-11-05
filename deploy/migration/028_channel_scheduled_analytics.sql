-- 028: Channel scheduled posts and analytics

-- Channel scheduled posts (recurring or one-time)
CREATE TABLE IF NOT EXISTS channel_scheduled_posts (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    company_id      uuid NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    template_id     uuid REFERENCES channel_templates(id) ON DELETE SET NULL,
    name            text NOT NULL,
    target_chat_ids bigint[] NOT NULL,
    filters         jsonb NOT NULL DEFAULT '{}',  -- ProductQuery
    grouping        jsonb DEFAULT '{}',
    inventory       jsonb DEFAULT '{}',
    cron_expr       text NOT NULL,  -- "0 9 * * 1" for Mon 9 AM
    timezone        text NOT NULL DEFAULT 'Africa/Addis_Ababa',
    status          text NOT NULL DEFAULT 'active',  -- active, paused, completed, error
    next_run_at     timestamptz NOT NULL,
    last_run_at     timestamptz,
    last_batch_id   uuid,
    error_message   text,
    created_by      bigint NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_scheduled_posts_next_run ON channel_scheduled_posts(next_run_at) WHERE status = 'active';
CREATE INDEX IF NOT EXISTS idx_scheduled_posts_workspace ON channel_scheduled_posts(workspace_id);

-- Updated timestamp trigger
CREATE OR REPLACE FUNCTION update_scheduled_post_updated_at()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS trg_scheduled_posts_updated_at ON channel_scheduled_posts;
CREATE TRIGGER trg_scheduled_posts_updated_at
    BEFORE UPDATE ON channel_scheduled_posts
    FOR EACH ROW EXECUTE FUNCTION update_scheduled_post_updated_at();

-- Channel post analytics (engagement metrics)
CREATE TABLE IF NOT EXISTS channel_post_analytics (
    post_id         uuid REFERENCES channel_posts(id) PRIMARY KEY,
    chat_id         bigint NOT NULL,
    views           int DEFAULT 0,
    forwards        int DEFAULT 0,
    replies         int DEFAULT 0,
    reactions       jsonb DEFAULT '{}',  -- {"👍": 5, "❤️": 3}
    link_clicks     int DEFAULT 0,
    last_fetched_at timestamptz,
    updated_at      timestamptz DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_channel_analytics_chat ON channel_post_analytics(chat_id);

-- Channel compliance rules (per workspace)
CREATE TABLE IF NOT EXISTS channel_compliance_rules (
    id                      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id            uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name                    text NOT NULL,
    require_rx_badge        boolean NOT NULL DEFAULT true,
    require_generic_name    boolean NOT NULL DEFAULT true,
    require_strength        boolean NOT NULL DEFAULT true,
    require_manufacturer    boolean NOT NULL DEFAULT true,
    disclaimer_template     text,
    approved_categories     text[] DEFAULT '{}',
    max_posts_per_day       int DEFAULT 10,
    blacklisted_keywords    text[] DEFAULT '{}',
    require_expiry_warning  boolean NOT NULL DEFAULT true,
    created_by              bigint NOT NULL,
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id)
);

-- Updated timestamp trigger for compliance rules
DROP TRIGGER IF EXISTS trg_channel_compliance_updated_at ON channel_compliance_rules;
CREATE TRIGGER trg_channel_compliance_updated_at
    BEFORE UPDATE ON channel_compliance_rules
    FOR EACH ROW EXECUTE FUNCTION update_channel_template_updated_at();

-- Seed default compliance rules for existing workspaces
INSERT INTO channel_compliance_rules (workspace_id, name, require_rx_badge, require_generic_name, require_strength, require_manufacturer, disclaimer_template, approved_categories, max_posts_per_day, blacklisted_keywords, require_expiry_warning, created_by)
SELECT id, 'Default Compliance', true, true, true, true,
       '📋 Prices subject to change. Rx items require valid prescription. Consult your healthcare provider.',
       ARRAY['analgesic','antibiotic','antimalarial','antihypertensive','antidiabetic','antiretroviral','vaccine','supplement'],
       10,
       ARRAY['cure','miracle','guaranteed','100% effective','best','no side effects','magic','instant'],
       true,
       owner_telegram_id
FROM workspaces
ON CONFLICT (workspace_id) DO NOTHING;