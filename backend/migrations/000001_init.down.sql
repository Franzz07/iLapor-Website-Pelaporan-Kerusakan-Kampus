-- 000001_init.down.sql
-- Reverts 000001_init.up.sql in reverse dependency order

DROP TABLE IF EXISTS jobs;
DROP TABLE IF EXISTS notifications;
DROP TABLE IF EXISTS report_status_history;
DROP TABLE IF EXISTS report_assignments;
DROP TABLE IF EXISTS report_classification_changes;
DROP TABLE IF EXISTS ai_analyses;
DROP TABLE IF EXISTS report_attachments;
DROP TABLE IF EXISTS reports;
DROP TABLE IF EXISTS telegram_state;
DROP TABLE IF EXISTS telegram_groups;
DROP TABLE IF EXISTS technicians;
DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS users;
