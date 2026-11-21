# Database Schema Design — PostgreSQL

> Status: **APPROVED Phase 0.**
> Belum ada migration yang dibuat. Diimplementasikan di Phase 2 sebagai migration versioned `[D-08]`.

## 1. Prinsip desain

- **PostgreSQL 16** (usulan), `gen_random_uuid()` (bawaan PG13+) untuk primary key yang tidak mudah ditebak; nomor tiket berurutan terpisah untuk manusia (`ticket_number`).
- Semua waktu `timestamptz` (UTC); ditampilkan sebagai `Asia/Jakarta`. Perhitungan SLA menggunakan **waktu kalender 24/7** `[D-17]`.
- Enum disimpan sebagai `text` + `CHECK` (lebih mudah dimigrasi daripada `CREATE TYPE ... ENUM`).
- `reports` menyimpan **nilai efektif** (kategori & prioritas yang sedang berlaku). Saat `NEEDS_REVIEW`, `location_category` dan `priority_score` tetap `NULL` sampai admin menetapkannya secara manual (tidak ada prioritas default).
- Riwayat percobaan AI disimpan di `ai_analyses`; seluruh koreksi kategori/prioritas oleh admin dicatat secara eksplisit di `report_classification_changes` **dan** `report_status_history` `[D-25]`.
- Foto disimpan di filesystem pada **named volume Docker Compose yang sama** (`uploads_data`) antara service `api` dan `worker`; DB hanya menyimpan metadata `[D-07]`.
- Antrian job (`jobs`) dengan lease & pemulihan job macet (`PROCESSING`) serta outbox notifikasi (`notifications`) berada di Postgres `[D-06]`.

## 2. ERD

```mermaid
erDiagram
    users ||--o{ sessions : has
    users ||--o{ reports : submits
    users |o--o| technicians : "is (optional web login)"
    users ||--o{ report_classification_changes : audits
    technicians ||--o{ report_assignments : takes
    reports ||--o{ report_assignments : has
    reports ||--o{ report_attachments : has
    reports ||--o{ ai_analyses : analyzed_by
    reports ||--o{ report_status_history : logs
    reports ||--o{ report_classification_changes : tracks
    reports ||--o{ notifications : triggers
    telegram_groups ||--o{ notifications : "target (optional)"

    users {
        uuid id PK
        text email UK
        text password_hash
        text full_name
        text role
        bool is_active
    }
    sessions {
        bytea token_hash PK
        uuid user_id FK
        timestamptz expires_at
    }
    technicians {
        uuid id PK
        uuid user_id FK "nullable, unique"
        text full_name
        text specialization "CLASSROOM|PUBLIC_INFRASTRUCTURE"
        bigint telegram_user_id UK
        text onboarding_status
    }
    telegram_groups {
        uuid id PK
        bigint chat_id UK
        text purpose "TECHNICIAN_GROUP|ADMIN_ALERT|ESCALATION"
        text specialization
    }
    reports {
        uuid id PK
        bigint ticket_number UK
        uuid reporter_id FK
        text description
        numeric latitude
        numeric longitude
        text status
        text ai_status
        text location_category "nullable until classified"
        smallint priority_score "nullable until classified"
        uuid assigned_technician_id FK
        timestamptz review_due_at
        timestamptz response_due_at
        timestamptz resolution_due_at
    }
    report_attachments {
        uuid id PK
        uuid report_id FK
        text kind "BEFORE|AFTER"
        text storage_key UK
    }
    ai_analyses {
        uuid id PK
        uuid report_id FK
        int attempt
        text status
    }
    report_classification_changes {
        bigint id PK
        uuid report_id FK
        text old_location_category
        text new_location_category
        smallint old_priority_score
        smallint new_priority_score
        uuid changed_by_user_id FK
        text reason
    }
    report_assignments {
        uuid id PK
        uuid report_id FK
        uuid technician_id FK
        timestamptz released_at
    }
    report_status_history {
        bigint id PK
        uuid report_id FK
        text from_status
        text to_status
    }
    notifications {
        uuid id PK
        text dedupe_key UK
        text status
    }
    jobs {
        uuid id PK
        text type
        text status "QUEUED|PROCESSING|DONE|FAILED"
        text locked_by
        timestamptz lease_expires_at
    }
```

## 3. Definisi tabel (DDL usulan)

```sql
-- ===== Identitas & akses =====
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

CREATE TABLE sessions (                      -- [D-03] session server-side
    token_hash   bytea PRIMARY KEY,          -- SHA-256 dari token acak; token mentah hanya di cookie
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    user_agent   text,
    ip           inet
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_expires_idx ON sessions (expires_at);

-- ===== Teknisi & Telegram =====
CREATE TABLE technicians (
    id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id                  uuid UNIQUE REFERENCES users(id) ON DELETE SET NULL, -- login web (opsional)
    full_name                text NOT NULL,
    specialization           text CHECK (specialization IN ('CLASSROOM','PUBLIC_INFRASTRUCTURE')),
    telegram_user_id         bigint UNIQUE,            -- diisi saat /start KODE
    telegram_username        text,
    telegram_private_chat_id bigint,                   -- untuk DM detail tugas
    onboarding_status        text NOT NULL DEFAULT 'PENDING_LINK'
                             CHECK (onboarding_status IN ('PENDING_LINK','PENDING_SPECIALIZATION','ACTIVE','DISABLED')),
    link_code_hash           bytea,                    -- [D-11] kode sekali pakai (hash)
    link_code_expires_at     timestamptz,
    pending_after_report_id  uuid,                     -- state percakapan: menunggu foto After
    created_at               timestamptz NOT NULL DEFAULT now(),
    updated_at               timestamptz NOT NULL DEFAULT now(),
    CHECK (onboarding_status <> 'ACTIVE' OR (specialization IS NOT NULL AND telegram_user_id IS NOT NULL))
);

CREATE TABLE telegram_groups (               -- [D-12], [D-18] tidak ada Chat ID di kode
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    chat_id         bigint NOT NULL UNIQUE,
    title           text NOT NULL,
    purpose         text NOT NULL CHECK (purpose IN ('TECHNICIAN_GROUP','ESCALATION','ADMIN_ALERT')),
    specialization  text CHECK (specialization IN ('CLASSROOM','PUBLIC_INFRASTRUCTURE')),
    is_active       boolean NOT NULL DEFAULT true,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((purpose = 'TECHNICIAN_GROUP') = (specialization IS NOT NULL))
);
-- satu grup aktif per spesialisasi; satu chat aktif per purpose non-teknisi
CREATE UNIQUE INDEX telegram_groups_active_spec_uq
    ON telegram_groups (specialization) WHERE is_active AND purpose = 'TECHNICIAN_GROUP';
CREATE UNIQUE INDEX telegram_groups_active_purpose_uq
    ON telegram_groups (purpose) WHERE is_active AND purpose <> 'TECHNICIAN_GROUP';

CREATE TABLE telegram_state (                -- offset long polling agar update tidak diproses ulang
    id             smallint PRIMARY KEY CHECK (id = 1),
    last_update_id bigint NOT NULL DEFAULT 0,
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- ===== Laporan =====
CREATE TABLE reports (
    id                      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    ticket_number           bigint GENERATED ALWAYS AS IDENTITY UNIQUE,  -- tampil sebagai ILP-000123
    reporter_id             uuid NOT NULL REFERENCES users(id),
    description             text NOT NULL CHECK (length(description) BETWEEN 10 AND 2000),
    location_note           text CHECK (length(location_note) <= 300),   -- gedung/lantai/ruang [D-14]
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
    -- jejak waktu untuk SLA kalender 24/7
    created_at              timestamptz NOT NULL DEFAULT now(),
    needs_review_at         timestamptz, -- terisi saat masuk NEEDS_REVIEW
    review_due_at           timestamptz, -- batas waktu peninjauan manual admin [D-22]
    review_escalated_at     timestamptz,
    dispatched_at           timestamptz,
    assigned_at             timestamptz, -- diterima teknisi (response SLA)
    started_at              timestamptz, -- mulai ditangani
    completed_at            timestamptz, -- diselesaikan (resolution SLA)
    response_due_at         timestamptz,
    resolution_due_at       timestamptz,
    response_escalated_at   timestamptz,
    resolution_escalated_at timestamptz,
    updated_at              timestamptz NOT NULL DEFAULT now(),
    CHECK ((latitude IS NULL) = (longitude IS NULL)),
    CHECK (latitude IS NOT NULL OR location_note IS NOT NULL),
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

CREATE TABLE ai_analyses (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    report_id         uuid NOT NULL REFERENCES reports(id) ON DELETE CASCADE,
    attempt           integer NOT NULL CHECK (attempt >= 1),
    provider          text NOT NULL,               -- 'mock' | 'gemini'
    model             text,                        -- diisi dari config
    prompt_version    text NOT NULL,
    status            text NOT NULL CHECK (status IN ('PROCESSING','COMPLETED','FAILED')),
    damage_summary    text,
    priority_score    smallint CHECK (priority_score BETWEEN 1 AND 5),
    location_category text CHECK (location_category IN ('CLASSROOM','PUBLIC_INFRASTRUCTURE')),
    priority_reason   text,
    raw_response      jsonb,                       -- untuk audit/debug; tanpa data pribadi
    error_code        text,                        -- TIMEOUT | RATE_LIMIT | INVALID_OUTPUT | NETWORK | WORKER_TIMEOUT
    error_message     text,
    started_at        timestamptz NOT NULL DEFAULT now(),
    finished_at       timestamptz,
    UNIQUE (report_id, attempt)
);

-- Audit trail khusus koreksi/penetapan kategori & prioritas oleh admin [D-25]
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
    reason                text NOT NULL CHECK (length(reason) BETWEEN 3 AND 500),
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
-- lapisan kedua anti-double-claim: hanya satu assignment aktif per laporan
CREATE UNIQUE INDEX report_assignments_active_uq ON report_assignments (report_id) WHERE released_at IS NULL;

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

-- ===== Outbox notifikasi =====
CREATE TABLE notifications (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    report_id           uuid REFERENCES reports(id) ON DELETE CASCADE,
    event_type          text NOT NULL,   -- REPORT_DISPATCHED, REPORT_CLAIMED, STATUS_CHANGED, REPORT_COMPLETED, AI_FAILED, MANUAL_REVIEW_SLA_BREACH, SLA_RESPONSE_BREACH, SLA_RESOLUTION_BREACH, CRITICAL_REPORT, CLASSIFICATION_CHANGED
    channel             text NOT NULL CHECK (channel IN ('TELEGRAM','IN_APP')),
    recipient_chat_id   bigint,          -- TELEGRAM
    recipient_user_id   uuid REFERENCES users(id), -- IN_APP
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
    read_at             timestamptz,     -- IN_APP
    created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notifications_pending_idx ON notifications (next_attempt_at) WHERE status = 'PENDING';
CREATE INDEX notifications_stuck_idx   ON notifications (lease_expires_at) WHERE status = 'SENDING';
CREATE INDEX notifications_user_idx    ON notifications (recipient_user_id, created_at DESC) WHERE channel = 'IN_APP';

-- ===== Antrian job [D-06] =====
CREATE TABLE jobs (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    type             text NOT NULL CHECK (type IN ('AI_ANALYSIS')),
    payload          jsonb NOT NULL,          -- {"report_id": "..."}
    dedupe_key       text UNIQUE,             -- 'ai:<report_id>:<n>' cegah job ganda
    status           text NOT NULL DEFAULT 'QUEUED' CHECK (status IN ('QUEUED','PROCESSING','DONE','FAILED')),
    attempts         integer NOT NULL DEFAULT 0,
    max_attempts     integer NOT NULL DEFAULT 3,
    run_at           timestamptz NOT NULL DEFAULT now(),
    locked_by        text,                    -- identitas worker pemegang lease (fencing)
    locked_at        timestamptz,
    lease_expires_at timestamptz,             -- dipakai reaper memulihkan job macet di PROCESSING
    last_error       text,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CHECK (status <> 'PROCESSING' OR (locked_by IS NOT NULL AND lease_expires_at IS NOT NULL))
);
CREATE INDEX jobs_ready_idx ON jobs (run_at) WHERE status = 'QUEUED';
CREATE INDEX jobs_stuck_idx ON jobs (lease_expires_at) WHERE status = 'PROCESSING';
```

### Query kunci

```sql
-- 1. Worker mengambil job berikutnya dengan lease (aman untuk multi-instance)
UPDATE jobs
   SET status = 'PROCESSING',
       locked_by = $1,
       locked_at = now(),
       lease_expires_at = now() + $2::interval,
       attempts = attempts + 1,
       updated_at = now()
 WHERE id = (
     SELECT id FROM jobs
      WHERE status = 'QUEUED' AND run_at <= now()
      ORDER BY run_at
      FOR UPDATE SKIP LOCKED
      LIMIT 1
 )
RETURNING id, type, payload, attempts, max_attempts;

-- 2. Job reaper memulihkan job yang terjebak di PROCESSING (lease habis)
SELECT id, payload, attempts, max_attempts
  FROM jobs
 WHERE status = 'PROCESSING' AND lease_expires_at < now()
 ORDER BY lease_expires_at
 FOR UPDATE SKIP LOCKED
 LIMIT 10;
-- Lalu: jika attempts < max_attempts → kembalikan ke QUEUED dengan backoff;
-- jika attempts >= max_attempts → set FAILED & transisikan laporan ke NEEDS_REVIEW.

-- 3. Penerapan hasil AI dengan perlindungan keputusan manual admin
UPDATE reports
   SET location_category = $2,
       category_source = 'AI',
       priority_score = $3,
       priority_source = 'AI',
       damage_summary = $4,
       priority_reason = $5,
       ai_status = 'COMPLETED',
       status = 'DISPATCHED',
       dispatched_at = now(),
       response_due_at = $6,
       resolution_due_at = $7,
       updated_at = now()
 WHERE id = $1
   AND status = 'SUBMITTED'
   AND category_source IS NULL
   AND priority_source IS NULL
RETURNING id;
-- Jika 0 baris: laporan sudah diklasifikasikan manual / bukan SUBMITTED → job ditandai DONE tanpa menimpa reports.

-- 4. Klaim tugas atomik (SELECT technicians FOR SHARE + UPDATE reports + INSERT assignment & history dalam 1 TX)
-- lihat backend-design.md §6

-- 5. Seed admin idempotent (tidak mereset password admin yang sudah ada)
INSERT INTO users (email, password_hash, full_name, role)
VALUES ($1, $2, 'Admin Fasilitas', 'ADMIN')
ON CONFLICT (lower(email)) DO NOTHING;
```

## 4. Alasan desain

| Keputusan | Alasan |
|---|---|
| `ai_status` terpisah dari `status` | Status laporan (alur kerja) dan status analisis AI berbeda; UI butuh keduanya. |
| `NEEDS_REVIEW` tanpa `priority_score`/`location_category` default | Prioritas 3 bukan prioritas final saat AI gagal; laporan menunggu penetapan admin dengan SLA peninjauan manual terpisah (`review_due_at`, konfigurasi awal 15 mnt dapat diubah untuk demo) `[D-22]`. |
| Perlindungan `WHERE status='SUBMITTED' AND category_source IS NULL AND priority_source IS NULL` | Mencegah hasil AI terlambat menimpa klasifikasi manual admin. |
| Tabel `report_classification_changes` terpisah | Menyimpan audit terstruktur nilai lama → nilai baru, sumber, aktor, dan alasan koreksi admin `[D-25]`; tetap dicatat juga di `report_status_history` untuk timeline. |
| `jobs.status = 'PROCESSING'` + `locked_by` + `lease_expires_at` | Memungkinkan pemulihan otomatis job yang terjebak saat worker crash dan *fencing* agar worker lama tidak menimpa hasil `[D-06]`. |
| Kolom waktu SLA di `reports` | Mencatat dibuat, masuk review, diterima, mulai ditangani, diselesaikan + due date snapshot (kalender 24/7). |
| `response_escalated_at` / `resolution_escalated_at` / `review_escalated_at` | Mencegah eskalasi ganda bersama `dedupe_key` outbox. |
| `report_assignments` + partial unique index + `SELECT technicians FOR SHARE` | Riwayat assignment + jaminan DB hanya satu assignment aktif + mencegah race condition perubahan spesialisasi teknisi saat klaim. |
| Lokasi `numeric(9,6)` bukan PostGIS | Presisi ±0,1 m cukup untuk Google Maps; PostGIS = over-engineering. |
| Token sesi & kode tautan disimpan sebagai hash | Kebocoran DB tidak membocorkan sesi/kode aktif. |
| `telegram_state.last_update_id` | Setelah restart, poller melanjutkan dari offset terakhir. |

## 5. Seed data (Phase 2)
- Admin awal via `cmd/seed` membaca `SEED_ADMIN_EMAIL`/`SEED_ADMIN_PASSWORD` dari `.env` `[D-21]`: **idempotent**, password di-hash (bcrypt/argon2), dan menggunakan `ON CONFLICT (lower(email)) DO NOTHING` sehingga menjalankan `cmd/seed` berulang kali **tidak pernah mereset password admin yang sudah ada**.
- Grup Telegram awal dapat diinisialisasi secara idempotent (`ON CONFLICT (chat_id) DO NOTHING`) lewat `cmd/seed` dari env opsional (`SEED_TG_*_CHAT_ID`) atau melalui API admin; tidak ada Chat ID yang di-hardcode di source code `[D-12]`, `[D-18]`.
