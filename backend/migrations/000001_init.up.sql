-- 000001_init.up.sql
-- Initial schema for Ilapor (Campus Facility Reporting System)
-- Follows docs/database/schema-design.md (APPROVED Phase 0)

-- ===== 1. Identitas & Akses =====
CREATE TABLE users (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email          text NOT NULL,
    password_hash  text NOT NULL,
    full_name      text NOT NULL CHECK (length(full_name) BETWEEN 1 AND 120),
    role           text NOT NULL CHECK (role IN ('REPORTER','ADMIN','TECHNICIAN')),
    is_active      boolean NOT NULL DEFAULT true,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_uq ON users (lower(email));

CREATE TABLE sessions (
    token_hash   bytea PRIMARY KEY,
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    user_agent   text,
    ip           inet
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_expires_idx ON sessions (expires_at);

-- ===== 2. Teknisi & Telegram =====
CREATE TABLE technicians (
    id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id                  uuid UNIQUE REFERENCES users(id) ON DELETE SET NULL,
    full_name                text NOT NULL CHECK (length(full_name) BETWEEN 1 AND 120),
    specialization           text CHECK (specialization IN ('CLASSROOM','PUBLIC_INFRASTRUCTURE')),
    telegram_user_id         bigint UNIQUE,
    telegram_username        text,
    telegram_private_chat_id bigint,
    onboarding_status        text NOT NULL DEFAULT 'PENDING_LINK'
                             CHECK (onboarding_status IN ('PENDING_LINK','PENDING_SPECIALIZATION','ACTIVE','DISABLED')),
    link_code_hash           bytea,
    link_code_expires_at     timestamptz,
    pending_after_report_id  uuid,
    created_at               timestamptz NOT NULL DEFAULT now(),
    updated_at               timestamptz NOT NULL DEFAULT now(),
    CHECK (onboarding_status <> 'ACTIVE' OR (specialization IS NOT NULL AND telegram_user_id IS NOT NULL))
);

CREATE TABLE telegram_groups (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    chat_id         bigint NOT NULL UNIQUE,
    title           text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    purpose         text NOT NULL CHECK (purpose IN ('TECHNICIAN_GROUP','ESCALATION','ADMIN_ALERT')),
    specialization  text CHECK (specialization IN ('CLASSROOM','PUBLIC_INFRASTRUCTURE')),
    is_active       boolean NOT NULL DEFAULT true,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((purpose = 'TECHNICIAN_GROUP') = (specialization IS NOT NULL))
);
CREATE UNIQUE INDEX telegram_groups_active_spec_uq
    ON telegram_groups (specialization) WHERE is_active AND purpose = 'TECHNICIAN_GROUP';
CREATE UNIQUE INDEX telegram_groups_active_purpose_uq
    ON telegram_groups (purpose) WHERE is_active AND purpose <> 'TECHNICIAN_GROUP';

CREATE TABLE telegram_state (
    id             smallint PRIMARY KEY CHECK (id = 1),
    last_update_id bigint NOT NULL DEFAULT 0,
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- ===== 3. Laporan & Lampiran =====
CREATE TABLE reports (
    id                      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    ticket_number           bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
    reporter_id             uuid NOT NULL REFERENCES users(id),
    description             text NOT NULL CHECK (length(description) BETWEEN 10 AND 2000),
    location_note           text CHECK (length(location_note) <= 300),
    latitude                numeric(9,6) CHECK (latitude BETWEEN -90 AND 90),
    longitude               numeric(9,6) CHECK (longitude BETWEEN -180 AND 180),
    gps_accuracy_m          real CHECK (gps_accuracy_m >= 0),
    status                  text NOT NULL DEFAULT 'SUBMITTED' CHECK (status IN
                            ('SUBMITTED','NEEDS_REVIEW','DISPATCHED','ASSIGNED','IN_PROGRESS','COMPLETED','REJECTED')),
    ai_status               text NOT NULL DEFAULT 'PENDING' CHECK (ai_status IN
                            ('PENDING','PROCESSING','COMPLETED','FAILED','SKIPPED')),
    location_category       text CHECK (location_category IN ('CLASSROOM','PUBLIC_INFRASTRUCTURE')),
    category_source         text CHECK (category_source IN ('AI','ADMIN')),
    priority_score          smallint CHECK (priority_score BETWEEN 1 AND 5),
    priority_source         text CHECK (priority_source IN ('AI','ADMIN')),
    damage_summary          text,
    priority_reason         text,
    assigned_technician_id  uuid REFERENCES technicians(id),
    created_at              timestamptz NOT NULL DEFAULT now(),
    needs_review_at         timestamptz,
    review_due_at           timestamptz,
    review_escalated_at     timestamptz,
    dispatched_at           timestamptz,
    assigned_at             timestamptz,
    started_at              timestamptz,
    completed_at            timestamptz,
    response_due_at         timestamptz,
    resolution_due_at       timestamptz,
    response_escalated_at   timestamptz,
    resolution_escalated_at timestamptz,
    updated_at              timestamptz NOT NULL DEFAULT now(),
    CHECK ((latitude IS NULL) = (longitude IS NULL)),
    CHECK (latitude IS NOT NULL OR (location_note IS NOT NULL AND length(btrim(location_note)) > 0)),
    CHECK (status <> 'NEEDS_REVIEW' OR (needs_review_at IS NOT NULL AND review_due_at IS NOT NULL)),
    CHECK (status NOT IN ('DISPATCHED','ASSIGNED','IN_PROGRESS','COMPLETED')
           OR (location_category IS NOT NULL AND priority_score IS NOT NULL)),
    CHECK (status NOT IN ('ASSIGNED','IN_PROGRESS','COMPLETED') OR assigned_technician_id IS NOT NULL)
);
CREATE INDEX reports_reporter_idx   ON reports (reporter_id, created_at DESC);
CREATE INDEX reports_status_idx     ON reports (status, created_at DESC);
CREATE INDEX reports_dashboard_idx  ON reports (location_category, priority_score, status);
CREATE INDEX reports_assignee_idx   ON reports (assigned_technician_id) WHERE assigned_technician_id IS NOT NULL;
CREATE INDEX reports_sla_open_idx   ON reports (response_due_at, resolution_due_at)
    WHERE status IN ('DISPATCHED','ASSIGNED','IN_PROGRESS');
CREATE INDEX reports_review_sla_idx ON reports (review_due_at)
    WHERE status = 'NEEDS_REVIEW' AND review_escalated_at IS NULL;

CREATE TABLE report_attachments (
    id                        uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    report_id                 uuid NOT NULL REFERENCES reports(id) ON DELETE CASCADE,
    kind                      text NOT NULL CHECK (kind IN ('BEFORE','AFTER')),
    storage_key               text NOT NULL UNIQUE,
    original_filename         text,
    mime_type                 text NOT NULL CHECK (mime_type IN ('image/jpeg','image/png','image/webp')),
    size_bytes                integer NOT NULL CHECK (size_bytes > 0),
    sha256                    bytea NOT NULL,
    source                    text NOT NULL CHECK (source IN ('WEB','TELEGRAM')),
    telegram_file_id          text,
    uploaded_by_user_id       uuid REFERENCES users(id),
    uploaded_by_technician_id uuid REFERENCES technicians(id),
    created_at                timestamptz NOT NULL DEFAULT now(),
    CHECK (uploaded_by_user_id IS NOT NULL OR uploaded_by_technician_id IS NOT NULL)
);
CREATE INDEX report_attachments_report_idx ON report_attachments (report_id, kind);

-- ===== 4. Analisis AI, Audit Klasifikasi, Assignment, & Riwayat Status =====
CREATE TABLE ai_analyses (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    report_id         uuid NOT NULL REFERENCES reports(id) ON DELETE CASCADE,
    attempt           integer NOT NULL CHECK (attempt >= 1),
    provider          text NOT NULL,
    model             text,
    prompt_version    text NOT NULL,
    status            text NOT NULL CHECK (status IN ('PROCESSING','COMPLETED','FAILED')),
    damage_summary    text,
    priority_score    smallint CHECK (priority_score BETWEEN 1 AND 5),
    location_category text CHECK (location_category IN ('CLASSROOM','PUBLIC_INFRASTRUCTURE')),
    priority_reason   text,
    raw_response      jsonb,
    error_code        text,
    error_message     text,
    started_at        timestamptz NOT NULL DEFAULT now(),
    finished_at       timestamptz,
    UNIQUE (report_id, attempt)
);

CREATE TABLE report_classification_changes (
    id                    bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    report_id             uuid NOT NULL REFERENCES reports(id) ON DELETE CASCADE,
    old_location_category text CHECK (old_location_category IN ('CLASSROOM','PUBLIC_INFRASTRUCTURE')),
    new_location_category text NOT NULL CHECK (new_location_category IN ('CLASSROOM','PUBLIC_INFRASTRUCTURE')),
    old_priority_score    smallint CHECK (old_priority_score BETWEEN 1 AND 5),
    new_priority_score    smallint NOT NULL CHECK (new_priority_score BETWEEN 1 AND 5),
    old_category_source   text CHECK (old_category_source IN ('AI','ADMIN')),
    old_priority_source   text CHECK (old_priority_source IN ('AI','ADMIN')),
    new_source            text NOT NULL DEFAULT 'ADMIN' CHECK (new_source IN ('ADMIN')),
    changed_by_user_id    uuid NOT NULL REFERENCES users(id),
    reason                text NOT NULL CHECK (length(btrim(reason)) BETWEEN 3 AND 500),
    created_at            timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX report_classification_changes_report_idx
    ON report_classification_changes (report_id, created_at);

CREATE TABLE report_assignments (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    report_id      uuid NOT NULL REFERENCES reports(id) ON DELETE CASCADE,
    technician_id  uuid NOT NULL REFERENCES technicians(id),
    assigned_at    timestamptz NOT NULL DEFAULT now(),
    via            text NOT NULL CHECK (via IN ('TELEGRAM','WEB','ADMIN')),
    released_at    timestamptz,
    release_reason text
);
CREATE UNIQUE INDEX report_assignments_active_uq
    ON report_assignments (report_id) WHERE released_at IS NULL;

CREATE TABLE report_status_history (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    report_id           uuid NOT NULL REFERENCES reports(id) ON DELETE CASCADE,
    from_status         text,
    to_status           text NOT NULL,
    actor_type          text NOT NULL CHECK (actor_type IN ('REPORTER','ADMIN','TECHNICIAN','SYSTEM')),
    actor_user_id       uuid REFERENCES users(id),
    actor_technician_id uuid REFERENCES technicians(id),
    note                text CHECK (length(note) <= 500),
    created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX report_status_history_report_idx ON report_status_history (report_id, created_at);

-- ===== 5. Outbox Notifikasi & Antrian Job =====
CREATE TABLE notifications (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    report_id           uuid REFERENCES reports(id) ON DELETE CASCADE,
    event_type          text NOT NULL,
    channel             text NOT NULL CHECK (channel IN ('TELEGRAM','IN_APP')),
    recipient_chat_id   bigint,
    recipient_user_id   uuid REFERENCES users(id),
    telegram_group_id   uuid REFERENCES telegram_groups(id),
    payload             jsonb NOT NULL,
    dedupe_key          text NOT NULL UNIQUE,
    status              text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','SENDING','SENT','FAILED')),
    attempts            integer NOT NULL DEFAULT 0,
    max_attempts        integer NOT NULL DEFAULT 5,
    next_attempt_at     timestamptz NOT NULL DEFAULT now(),
    locked_by           text,
    lease_expires_at    timestamptz,
    last_error          text,
    sent_at             timestamptz,
    telegram_message_id bigint,
    read_at             timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notifications_pending_idx ON notifications (next_attempt_at) WHERE status = 'PENDING';
CREATE INDEX notifications_stuck_idx   ON notifications (lease_expires_at) WHERE status = 'SENDING';
CREATE INDEX notifications_user_idx    ON notifications (recipient_user_id, created_at DESC) WHERE channel = 'IN_APP';

CREATE TABLE jobs (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    type             text NOT NULL CHECK (type IN ('AI_ANALYSIS')),
    payload          jsonb NOT NULL,
    dedupe_key       text UNIQUE,
    status           text NOT NULL DEFAULT 'QUEUED' CHECK (status IN ('QUEUED','PROCESSING','DONE','FAILED')),
    attempts         integer NOT NULL DEFAULT 0,
    max_attempts     integer NOT NULL DEFAULT 3,
    run_at           timestamptz NOT NULL DEFAULT now(),
    locked_by        text,
    locked_at        timestamptz,
    lease_expires_at timestamptz,
    last_error       text,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CHECK (status <> 'PROCESSING' OR (locked_by IS NOT NULL AND lease_expires_at IS NOT NULL))
);
CREATE INDEX jobs_ready_idx ON jobs (run_at) WHERE status = 'QUEUED';
CREATE INDEX jobs_stuck_idx ON jobs (lease_expires_at) WHERE status = 'PROCESSING';
