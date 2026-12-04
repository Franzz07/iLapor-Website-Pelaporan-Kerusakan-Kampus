-- 000003_attachment_video_mime.up.sql
-- Allows MP4 and WebM video evidence in report_attachments alongside existing photos.
-- Existing image rows remain valid; photo vs video is distinguished by mime_type prefix.

ALTER TABLE report_attachments
    DROP CONSTRAINT IF EXISTS report_attachments_mime_type_check;

ALTER TABLE report_attachments
    ADD CONSTRAINT report_attachments_mime_type_check
    CHECK (mime_type IN ('image/jpeg','image/png','image/webp','video/mp4','video/webm'));

-- Video evidence is reporter-only (BEFORE); AFTER evidence from technicians stays photo-only.
ALTER TABLE report_attachments
    ADD CONSTRAINT report_attachments_after_image_only_chk
    CHECK (kind = 'BEFORE' OR mime_type LIKE 'image/%');
