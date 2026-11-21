-- 000002_technician_is_active.up.sql
-- Adds explicit is_active column to technicians and allows web-created technicians
-- to be active with a required specialization prior to Phase 5 Telegram onboarding.

ALTER TABLE technicians
    ADD COLUMN is_active boolean NOT NULL DEFAULT true;

ALTER TABLE technicians
    DROP CONSTRAINT IF EXISTS technicians_check;

ALTER TABLE technicians
    ADD CONSTRAINT technicians_specialization_required_chk
    CHECK (NOT is_active OR specialization IS NOT NULL);

CREATE INDEX technicians_active_spec_idx
    ON technicians (specialization, created_at DESC)
    WHERE is_active = true;
