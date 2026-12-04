-- 000003_attachment_video_mime.down.sql
-- Reverts 000003_attachment_video_mime.up.sql.
-- Refuses to run while video rows exist so evidence is never silently deleted.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM report_attachments WHERE mime_type LIKE 'video/%') THEN
        RAISE EXCEPTION 'cannot revert 000003: report_attachments still contains video rows; export or remove them manually first';
    END IF;
END
$$;

ALTER TABLE report_attachments
    DROP CONSTRAINT IF EXISTS report_attachments_after_image_only_chk;

ALTER TABLE report_attachments
    DROP CONSTRAINT IF EXISTS report_attachments_mime_type_check;

ALTER TABLE report_attachments
    ADD CONSTRAINT report_attachments_mime_type_check
    CHECK (mime_type IN ('image/jpeg','image/png','image/webp'));
