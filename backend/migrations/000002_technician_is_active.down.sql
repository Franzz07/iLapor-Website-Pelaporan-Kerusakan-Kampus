-- 000002_technician_is_active.down.sql
-- Reverts 000002_technician_is_active.up.sql

DROP INDEX IF EXISTS technicians_active_spec_idx;

ALTER TABLE technicians
    DROP CONSTRAINT IF EXISTS technicians_specialization_required_chk;

ALTER TABLE technicians
    DROP COLUMN IF EXISTS is_active;

ALTER TABLE technicians
    ADD CONSTRAINT technicians_check
    CHECK (onboarding_status <> 'ACTIVE' OR (specialization IS NOT NULL AND telegram_user_id IS NOT NULL));
