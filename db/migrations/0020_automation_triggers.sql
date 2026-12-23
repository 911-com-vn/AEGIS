-- F19 Integrations + event-driven automations (spec 2026-12-21-aegis-f19-integrations-automations-design.md §4).
-- Up-only, ONE transaction (run.sh --single-transaction). NEVER edit 0015_automations.sql (R7).
-- 0016 factories / 0017 work_items run before this file (phase F15 -> F16 -> F19).

BEGIN;

ALTER TABLE automations
  ADD COLUMN IF NOT EXISTS factory_id             TEXT,
  ADD COLUMN IF NOT EXISTS name                   TEXT,
  ADD COLUMN IF NOT EXISTS display_name           TEXT,
  ADD COLUMN IF NOT EXISTS trigger_index          SMALLINT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS trigger_spec           JSONB NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN IF NOT EXISTS target_worker          TEXT,
  ADD COLUMN IF NOT EXISTS target_stage           TEXT,
  ADD COLUMN IF NOT EXISTS target_overrides       JSONB NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN IF NOT EXISTS definition_snapshot_id TEXT,
  ADD COLUMN IF NOT EXISTS last_status            TEXT,
  ADD COLUMN IF NOT EXISTS last_error             TEXT;

ALTER TABLE automations
  ADD CONSTRAINT automations_factory_fk FOREIGN KEY (factory_id) REFERENCES factories(id) ON DELETE CASCADE,
  ADD CONSTRAINT automations_definition_fk FOREIGN KEY (definition_snapshot_id) REFERENCES factory_definitions(id) ON DELETE SET NULL;

ALTER TABLE automations DROP CONSTRAINT IF EXISTS automations_trigger_kind_check;
ALTER TABLE automations ADD CONSTRAINT automations_trigger_kind_check
  CHECK (trigger_kind IN ('interval','cron','event','webhook'));

CREATE UNIQUE INDEX IF NOT EXISTS automations_factory_name_trigger_uidx
  ON automations (factory_id, name, trigger_index) WHERE factory_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS automations_factory_trigger_idx
  ON automations (factory_id, enabled, trigger_kind);

CREATE TABLE IF NOT EXISTS integration_deliveries (
  id                     TEXT PRIMARY KEY,          -- dlv_<ULID>
  source                 TEXT NOT NULL,             -- github|linear|slack|<webhook-name>
  delivery_id            TEXT NOT NULL,             -- X-GitHub-Delivery | body.webhookId | event_id | …
  workspace_id           TEXT,                      -- NULL khi chữ ký chưa verify
  factory_id             TEXT,                      -- factory của match đầu tiên (NULL nếu ignored)
  event_kind             TEXT NOT NULL DEFAULT '',  -- canonical, vd github.pull_request_opened
  action                 TEXT NOT NULL DEFAULT '',
  signature_ok           BOOLEAN NOT NULL,
  received_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  payload_sha256         TEXT NOT NULL,
  payload                JSONB,                     -- NULL nếu signature_ok=false
  process_status         TEXT NOT NULL DEFAULT 'accepted'
    CHECK (process_status IN ('accepted','matched','dispatched','done','ignored','failed','rejected')),
  processed              BOOLEAN NOT NULL DEFAULT FALSE,
  processed_at           TIMESTAMPTZ,
  attempts               INT NOT NULL DEFAULT 0,
  error                  TEXT,
  matched_automation_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
  work_item_id           TEXT,                      -- work item đầu tiên (tiện tra cứu)
  work_item_ids          JSONB NOT NULL DEFAULT '[]'::jsonb,
  UNIQUE (source, delivery_id)
);
CREATE INDEX IF NOT EXISTS integration_deliveries_factory_idx
  ON integration_deliveries (factory_id, received_at DESC);
CREATE INDEX IF NOT EXISTS integration_deliveries_pending_idx
  ON integration_deliveries (process_status) WHERE processed = FALSE;
CREATE INDEX IF NOT EXISTS integration_deliveries_retention_idx
  ON integration_deliveries (received_at);

-- BỔ SUNG ngoài danh sách tối thiểu của anchor: outbox reply bền vững.
CREATE TABLE IF NOT EXISTS integration_replies (
  id           TEXT PRIMARY KEY,                    -- rpl_<ULID>
  work_item_id TEXT NOT NULL,
  source       TEXT NOT NULL,
  kind         TEXT NOT NULL,                       -- ack|progress|question|result|error
  dedupe_key   TEXT NOT NULL,                       -- wi + event_seq + kind
  target_ref   JSONB NOT NULL,                      -- {repo,number} | {issue} | {channel,thread_ts}
  body         TEXT NOT NULL,
  state        TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','sent','failed','skipped')),
  attempts     INT NOT NULL DEFAULT 0,
  external_ref TEXT,
  last_error   TEXT,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  sent_at      TIMESTAMPTZ,
  UNIQUE (dedupe_key)
);
CREATE INDEX IF NOT EXISTS integration_replies_pending_idx
  ON integration_replies (state, created_at) WHERE state = 'pending';

COMMIT;
