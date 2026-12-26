-- 0042: allow the db_change trigger kind (F19 D19.11(d)).
-- 0020 listed the kinds before db_change existed, so creating one always failed.
ALTER TABLE automations DROP CONSTRAINT IF EXISTS automations_trigger_kind_check;
ALTER TABLE automations ADD CONSTRAINT automations_trigger_kind_check
  CHECK (trigger_kind IN ('interval','cron','event','webhook','db_change'));
