# Ilapor — Campus Facility Reporting System

Sistem pelaporan kerusakan fasilitas kampus berbasis **Modular Monolith** (Next.js + TypeScript, Go API & Background Worker, PostgreSQL, Gemini AI, dan Telegram Bot).

> **Status Saat Ini:** Phase 5: Telegram Bot Integration (Phase 0 sampai Phase 5 selesai: PostgreSQL Migration `000001` sampai `000003`, Auth & RBAC, Bukti Foto & Video Tervalidasi, Frontend Web Pelapor & Admin, PostgreSQL Job Queue `SKIP LOCKED` + Reaper, Google Gemini Vision AI Analyzer, serta **Telegram Bot Teknisi via Singleton Long Polling, Outbox Delivery, Onboarding Kode Sekali Pakai, dan Bukti Foto AFTER**).

---

## 1. Prasyarat Instalasi

- **Docker Engine** (24+) dan **Docker Compose v2** (`docker compose`)
- *(Opsional untuk development non-container)*:
  - **Go** `1.27.4+`
  - **Node.js** `20+` & `npm`

---

## 2. Struktur Project

```text
.
├── backend/                        # Codebase Go (Modular Monolith)
│   ├── cmd/
│   │   ├── api/main.go             # Entry point HTTP API server (:8080 internal)
│   │   ├── worker/main.go          # Entry point Background Worker (:8081 internal health)
│   │   └── seed/main.go            # Entry point idempotent seeder (Phase 2)
│   ├── internal/
│   │   ├── config/                 # Pembaca & validator environment variable
│   │   ├── platform/               # Database pool (pgx), HTTP middleware/error envelope, slog redaction, clock
│   │   ├── storage/                # Abstraksi penyimpanan foto (shared volume /data/uploads)
│   │   ├── auth/                   # (Phase 2) Autentikasi, session, RBAC
│   │   ├── report/                 # (Phase 2) Domain laporan & state machine
│   │   ├── attachment/             # (Phase 2) Validasi file & metadata foto Before/After
│   │   ├── analysis/               # (Phase 2/4) Interface Analyzer, Runner, MockAnalyzer & subpaket gemini/
│   │   ├── technician/             # (Phase 2/5) Teknisi, spesialisasi, grup Telegram
│   │   ├── dispatch/               # (Phase 5) Routing laporan ke grup teknisi
│   │   ├── telegram/               # (Phase 5) Long polling bot (advisory lock)
│   │   ├── notification/           # (Phase 5/6) Outbox notifikasi
│   │   ├── sla/                    # (Phase 6) Kalkulasi & scanner SLA kalender 24/7
│   │   └── jobs/                   # (Phase 2) Antrian job Postgres SKIP LOCKED + reaper
│   ├── migrations/                 # (Phase 2) File migrasi SQL versioned
│   ├── Dockerfile                  # Multi-stage build (non-root appuser 10001:10001)
│   └── go.mod
├── frontend/                       # Aplikasi Web Next.js (App Router + TypeScript + Tailwind CSS)
│   ├── src/app/                    # Halaman UI & proxy same-origin /api/*
│   ├── next.config.ts              # Konfigurasi standalone & rewrites() proxy ke http://api:8080
│   ├── Dockerfile                  # Multi-stage build (non-root nextjs 1001:1001)
│   └── package.json
├── docs/                           # Dokumen arsitektur Phase 0 (APPROVED)
│   ├── architecture/
│   ├── database/
│   ├── api/
│   ├── workflows/
│   └── development-roadmap.md
├── .env.example                    # Template variabel lingkungan (tanpa nilai rahasia)
├── .gitignore                      # Mengabaikan .env, uploads, node_modules, build artifacts
└── docker-compose.yml              # Orkestrasi frontend, api, worker, postgres, dan volumes
```

---

## 3. Konfigurasi Environment

1. Salin `.env.example` menjadi `.env`:
   ```bash
   cp .env.example .env
   ```
2. **Keamanan Rahasia:**
   - File `.env` sudah masuk ke dalam `.gitignore` dan `.dockerignore` sehingga tidak akan pernah ter-commit ke Git atau masuk ke layer Docker image.
   - Simpan `GEMINI_API_KEY` hanya di file `.env` lokal ketika menggunakan `AI_PROVIDER=gemini` (dapatkan API key resmi melalui Google AI Studio). Pada `docker-compose.yml`, `GEMINI_API_KEY` hanya diteruskan ke container `worker` (*least-privilege*); container `api` dan `frontend` tidak pernah memegang API key tersebut.
   - Simpan `TELEGRAM_BOT_TOKEN` dan `TELEGRAM_ENABLED=true` hanya di file `.env` lokal ketika mengaktifkan Bot Telegram pada Phase 5. Pada `docker-compose.yml`, `TELEGRAM_BOT_TOKEN` hanya diteruskan ke container `worker` (*least-privilege*); container `api` dipaksa `TELEGRAM_BOT_TOKEN=""`.
   - Logger backend (`internal/platform/logging`) dan `jobs.SanitizeErrorMessage` secara otomatis menyensor atribut sensitif (`password`, `secret`, `token`, `api_key`, `x-goog-api-key`, `AIza...`, `database_url`, `cookie`) agar rahasia tidak pernah bocor ke log maupun kolom error database.

---

## 4. Arsitektur Jaringan, Proxy Next.js, & Shared Volume

- **Satu Origin (`[D-04]`, `[D-23]`):** Hanya container `frontend` yang mempublikasikan port ke host (`${FRONTEND_PORT:-3000}:3000`). Browser hanya mengakses `/api/*` pada origin frontend.
- **Next.js Proxy (`rewrites()`) & Trusted Proxy Client IP:**
  - `frontend/next.config.ts` meneruskan `/api/:path*` ke `${INTERNAL_API_URL}/api/:path*` (`http://api:8080/api/:path*`) di jaringan Docker `app_network`, dengan `experimental.proxyTimeout` **60 detik** (`API_PROXY_TIMEOUT_MS=60000`, margin 15 detik di atas timeout baca/tulis backend Go **45 detik**).
  - Karena `rewrites()` bawaan Next.js 15.1.6 (`proxy-request.js`) membuat instance `http-proxy` tanpa `xfwd: true`, container `frontend` memuat preload hook `frontend/trusted-proxy-preload.cjs` pada boundary `http.Server` Node.js yang menulis ulang `X-Forwarded-For` dan `X-Real-IP` dengan alamat TCP socket peer asli (`req.socket.remoteAddress`) serta menghapus header `X-Forwarded-For`/`Forwarded` palsu dari klien.
  - Di sisi Go API, `TrustedProxyChecker` (`TRUSTED_PROXY_CIDRS`, default `127.0.0.1/32,::1/128,172.16.0.0/12`) hanya mempercayai `X-Forwarded-For` apabila `r.RemoteAddr` berasal dari reverse proxy aplikasi yang tepercaya dan mengambil entri **paling kanan** (*rightmost hop*), sehingga manipulasi header oleh klien tidak dapat melewati `LoginRateLimiter`.
  - *Catatan Skalabilitas Rate Limiter:* `LoginRateLimiter` saat ini menyimpan bucket percobaan login di memori proses Go (sesuai untuk MVP Modular Monolith dengan 1 instance `api`). Apabila `api` dijalankan dalam beberapa replica di masa depan, penyimpanan rate limiter perlu dipindahkan ke shared/distributed storage (misalnya PostgreSQL atau Redis).
- **Keamanan Cookie (`COOKIE_SECURE`):**
  - Pada mode `APP_ENV=development` (HTTP lokal), `COOKIE_SECURE=false` diizinkan agar browser dapat mengirim cookie sesi melalui `http://localhost:3000`.
  - Pada mode `APP_ENV=production` (HTTPS), `config.Load()` **mewajibkan** `COOKIE_SECURE=true` dan akan gagal start (*fail-fast*) dengan pesan error eksplisit bila `COOKIE_SECURE=false`. Cookie selalu menggunakan `HttpOnly`, `SameSite=Lax`, dan `Path=/`.
- **Segmentasi Dua Jaringan Docker (`db_internal` & `app_network`):**
  - `db_internal` (`driver: bridge`, `internal: true`): hanya menghubungkan `postgres`, `api`, dan `worker`. Karena `internal: true` menonaktifkan default gateway/NAT keluar, `postgres` terisolasi penuh dari internet maupun dari container `frontend`.
  - `app_network` (`driver: bridge`, `internal: false`): menghubungkan `frontend`, `api`, dan `worker`. Mengizinkan `frontend` meneruskan request `/api/*` ke `api:8080`, serta mengizinkan `api` dan `worker` melakukan koneksi **outbound** ke layanan eksternal (Gemini API & Telegram Bot API pada Phase 4–5), sementara `api` dan `worker` tetap tidak mempublikasikan `ports:` ke host.
- **Shared Volume Penyimpanan Foto (`[D-07]`):** Service `api` dan `worker` me-mount named volume yang sama (`uploads_data:/data/uploads`) dan berjalan dengan user non-root yang identik (`10001:10001`), sehingga file foto yang disimpan oleh `api` dapat langsung dibaca oleh `worker` dan sebaliknya.

---

## 5. Cara Menjalankan & Menghentikan Aplikasi

### Menjalankan seluruh service dengan Docker Compose
```bash
cp .env.example .env
docker compose up -d --build
```

### Melihat status container dan log
```bash
docker compose ps
docker compose logs -f api worker frontend
```

### Menghentikan service
```bash
# Menghentikan container (data volume postgres_data dan uploads_data tetap tersimpan)
docker compose down

# Menghentikan container SEKALIGUS menghapus volume (reset data lokal)
docker compose down -v
```

---

## 6. Cara Memeriksa Health Check

1. **Melalui halaman web Frontend:**
   Buka `http://localhost:3000` di browser. Halaman awal akan otomatis memanggil `/api/v1/healthz` dan `/api/v1/readyz` melalui proxy Next.js.

2. **Melalui `curl` lewat proxy Frontend (satu-satunya port yang diekspos ke host):**
   ```bash
   # Liveness check API lewat proxy Next.js
   curl -i http://localhost:3000/api/v1/healthz

   # Readiness check API (memeriksa koneksi PostgreSQL & writability shared volume /data/uploads)
   curl -i http://localhost:3000/api/v1/readyz
   ```

3. **Memeriksa status internal container API, Worker, dan PostgreSQL:**
   ```bash
   # Health probe binary API di dalam container
   docker compose exec api /app/api -healthcheck

   # Health & readiness probe binary Worker di dalam container (loopback 127.0.0.1:8081)
   docker compose exec worker /app/worker -healthcheck

   # Kesiapan PostgreSQL
   docker compose exec postgres pg_isready -U ilapor -d ilapor
   ```

---

## 7. Cara Menjalankan Database Migration & Seeder (Phase 2)

File migrasi versioned terletak di `backend/migrations/` (`000001_init`, `000002_technician_is_active`, dan `000003_attachment_video_mime`) dan dieksekusi secara transaksional dengan **PostgreSQL advisory lock** melalui binary `/app/migrate` (tidak pernah menjalankan `down` secara otomatis saat startup):

```bash
# 1. Menjalankan seluruh migration yang belum diterapkan (transaksional)
docker compose exec api /app/migrate up

# 2. Memeriksa status dan versi migration yang sudah diterapkan di database
docker compose exec api /app/migrate status

# 3. Rollback 1 versi migration terakhir (wajib menyertakan -confirm-version=<versi_aktif>)
docker compose exec api /app/migrate down -confirm-version=2

# 4. Menjalankan idempotent bootstrap admin seeder (membaca SEED_ADMIN_EMAIL & SEED_ADMIN_PASSWORD)
docker compose exec api /app/seed
```

---

## 8. Attachment Module (`internal/attachment` & `internal/storage`)

- **Batas Konfigurasi & Penyimpanan:**
  - `UPLOAD_DIR` (default `/data/uploads`): shared Docker volume (`uploads_data`) yang di-mount ke container `api` dan `worker` dengan UID/GID non-root identik (`10001:10001`).
  - `UPLOAD_MAX_BYTES` (default `5242880` / 5 MB per foto) dan `UPLOAD_MAX_VIDEO_BYTES` (default `26214400` / 25 MB per video): ditegakkan secara *streaming* (`http.MaxBytesReader` + `countingHashReader`), tidak mengandalkan header `Content-Length`.
  - `UPLOAD_MAX_FILES` (default `5` file gabungan per laporan per jenis `BEFORE` / `AFTER`): ditegakkan di dalam transaksi PostgreSQL dengan mengunci baris laporan (`SELECT id FROM reports WHERE id = $1 FOR UPDATE`).
- **Format & Keamanan File:**
  - Menerima foto **`image/jpeg`** (`.jpg`), **`image/png`** (`.png`), **`image/webp`** (`.webp`) dan video **`video/mp4`** (`.mp4`), **`video/webm`** (`.webm`) yang diverifikasi ketat dari **magic bytes**, bukan dari ekstensi nama file atau header `Content-Type` klien. Video hanya disimpan sebagai bukti operasional teknisi/admin dan **tidak** dikirim ke Gemini AI pada Phase 4.
  - Nama file penyimpanan di disk dibangkitkan secara acak menggunakan **UUIDv4** (`before/<uuid>.<ext>` atau `after/<uuid>.<ext>`) dan menolak *overwrite* (`os.Link` atomic + `os.ErrExist`). Nama file asli klien disanitasi (`SanitizeOriginalFilename`) dari karakter path traversal (`..`, `/`, `\`) dan hanya disimpan sebagai metadata tampilan.
  - **Kompensasi Kegagalan Transaksi:** Apabila penulisan file ke `/data/uploads` berhasil tetapi transaksi penyimpanan metadata di PostgreSQL gagal, service otomatis menjalankan kompensasi `storage.Delete()` agar tidak ada file yatim (*orphan file*) yang tertinggal di volume.
  - **Integritas Download:** Endpoint download memverifikasi bahwa ukuran byte, magic bytes MIME type, dan digest `SHA-256` file di disk cocok dengan metadata di PostgreSQL, serta mengirim header `X-Content-Type-Options: nosniff` dan `Content-Disposition: inline; filename="attachment-<id>.<ext>"`.
- **Aturan Sinkronisasi Assignment & Otorisasi Transaksional (`report_assignments` & `reports`):**
  - Sumber kebenaran penugasan teknisi menggunakan tabel **`report_assignments`** (`WHERE released_at IS NULL`, dilindungi partial unique index `report_assignments_active_uq`) yang wajib sinkron dengan kolom denormalisasi **`reports.assigned_technician_id`** dan **`reports.status IN ('ASSIGNED', 'IN_PROGRESS')`**.
  - Untuk mencegah celah *Time-Of-Check to Time-Of-Use* (**TOCTOU** / *race condition*) saat teknisi dinonaktifkan atau laporan dipindahtugaskan di tengah proses unggah file, `SaveWithLimitTx` melakukan validasi ulang dan penguncian baris di dalam transaksi database dengan urutan penguncian kanonik bebas-*deadlock* (sesuai `backend-design.md §6`):
    1. `SELECT is_active, onboarding_status FROM technicians WHERE id = $1 FOR SHARE`
    2. `SELECT id, reporter_id, assigned_technician_id, status FROM reports WHERE id = $1 FOR UPDATE`
    3. `SELECT technician_id FROM report_assignments WHERE report_id = $1 AND released_at IS NULL FOR SHARE`
  - Apabila pada saat transaksi commit teknisi sudah dinonaktifkan atau assignment sudah berpindah ke teknisi lain, transaksi ditolak (`403 FORBIDDEN`) dan file yang sudah ditulis ke `/data/uploads` langsung dihapus melalui mekanisme kompensasi (`storage.Delete()`).
- **Otorisasi & Endpoint:**
  - `POST /api/v1/reports/{id}/attachments/before` — Unggah foto `BEFORE` (hanya `REPORTER` pemilik laporan).
  - `POST /api/v1/reports/{id}/attachments/after` (atau `POST /api/v1/technician/tasks/{id}/after-photos`) — Unggah foto `AFTER` (hanya `TECHNICIAN` aktif yang memiliki assignment aktif di `report_assignments` dan `reports.assigned_technician_id`).
  - `GET /api/v1/reports/{id}/attachments` — Daftar metadata lampiran laporan (`ADMIN`, `REPORTER` pemilik laporan, atau `TECHNICIAN` aktif yang ditugaskan).
  - `GET /api/v1/reports/{id}/attachments/{attachmentId}` — Unduh/tampilkan file foto dengan verifikasi otorisasi & integritas metadata.
  - `DELETE /api/v1/reports/{id}/attachments/{attachmentId}` — Hapus lampiran (`ADMIN` atau `REPORTER` pemilik laporan untuk foto `BEFORE`).

---

## 9. Technician Module (`internal/technician`)

- **Spesialisasi Teknisi:**
  - `CLASSROOM` — Fasilitas ruang kelas & akademik.
  - `PUBLIC_INFRASTRUCTURE` — Fasilitas umum & infrastruktur kampus.
  - Setiap teknisi memiliki satu spesialisasi (`CHECK (specialization IN ('CLASSROOM', 'PUBLIC_INFRASTRUCTURE'))`) dan status aktif (`is_active boolean NOT NULL DEFAULT true`). Teknisi nonaktif tidak memenuhi syarat (*ineligible*) untuk menerima penugasan maupun mengunggah foto `AFTER`.
- **Provisioning Akun User `TECHNICIAN` oleh Admin (`api-design.md §2`):**
  - Registrasi publik (`POST /api/v1/auth/register`) selalu memaksa role `REPORTER` untuk mencegah eskalasi privilese.
  - Pembuatan teknisi melalui `POST /api/v1/admin/technicians` (khusus `ADMIN`) mendukung 3 mode provisioning sesuai `api-design.md`:
    1. **Atomic Web Account + Technician Profile Provisioning:** Admin menyertakan `email` dan `password` (8–72 karakter) beserta `full_name` dan `specialization`. Dalam satu transaksi PostgreSQL, sistem membuat baris `users` baru dengan `role = 'TECHNICIAN'` (password di-hash dengan bcrypt cost 12) dan menautkannya ke baris `technicians` baru.
    2. **Menautkan User `TECHNICIAN` yang Sudah Ada:** Admin menyertakan `user_id` dari akun yang sudah ber-role `TECHNICIAN` (menolak user ber-role `REPORTER`/`ADMIN` dengan `400 VALIDATION_ERROR`).
    3. **Profil Teknisi Tanpa Akun Web (`user_id` kosong):** Untuk teknisi yang nantinya hanya beroperasi melalui Telegram Bot pada Phase 5.
- **Otorisasi & Endpoint:**
  - `POST /api/v1/admin/technicians` (`ADMIN`) — Membuat profil teknisi baru (+opsional provisioning akun web `TECHNICIAN` via `email` & `password` atau menautkan `user_id`).
  - `GET /api/v1/admin/technicians?page=1&page_size=20&specialization=...&is_active=...` (`ADMIN`) — Daftar teknisi dengan filter dan paginasi.
  - `GET /api/v1/admin/technicians/{id}` (`ADMIN`) — Detail profil teknisi.
  - `PATCH /api/v1/admin/technicians/{id}` (`ADMIN`) — Memperbarui nama lengkap, spesialisasi, dan status aktif teknisi.
  - `PATCH /api/v1/admin/technicians/{id}/status` (`ADMIN`) — Mengaktifkan atau menonaktifkan akun teknisi (`is_active: true/false`).
  - `GET /api/v1/technician/profile` (`TECHNICIAN`) — Teknisi melihat profil miliknya sendiri.
  - `PATCH /api/v1/technician/profile` (`TECHNICIAN`) — Teknisi memperbarui `full_name` miliknya sendiri (percobaan mengubah `specialization` atau `is_active` sendiri ditolak dengan `403 FORBIDDEN`).

---

## 10. Report Module (`internal/report`)

- **Kategori & Skala Prioritas:**
  - Kategori Lokasi (`location_category`): `CLASSROOM` dan `PUBLIC_INFRASTRUCTURE`.
  - Skala Prioritas (`priority_score`): `1` sampai `5`.
  - **Tanpa Prioritas Default pada `NEEDS_REVIEW` (`[D-22]`):** Apabila analisis AI gagal atau belum tersedia, `MarkNeedsReview` memindahkan status laporan ke `NEEDS_REVIEW` dengan `ai_status = 'FAILED'`, membiarkan `location_category = NULL` dan `priority_score = NULL` (tidak pernah menetapkan prioritas default 3), serta menjadwalkan `review_due_at = needs_review_at + SLA_MANUAL_REVIEW`.
- **Pembuatan Laporan & Integrasi Foto `BEFORE`:**
  - `POST /api/v1/reports` (`REPORTER`) menerima `multipart/form-data` (deskripsi, `location_note`, `latitude`, `longitude`, `gps_accuracy_m`, serta 1–3 foto `BEFORE`) maupun `application/json`.
  - Identitas pelapor selalu diambil dari sesi terautentikasi (`caller.ID`), mengabaikan parameter `reporter_id` dari klien.
  - Setiap file foto divalidasi secara streaming menggunakan `attachment.StreamValidateAndStore`. Penyimpanan baris `reports` (`SUBMITTED`, `ai_status = 'PENDING'`), metadata `report_attachments` (`BEFORE`), `report_status_history` awal, dan `jobs` (`AI_ANALYSIS`, `QUEUED`) dilakukan dalam **satu transaksi PostgreSQL**. Jika salah satu file tidak valid atau transaksi database gagal, seluruh file yang terlanjur ditulis langsung dihapus melalui mekanisme kompensasi (`storage.Delete()`).
- **State Machine, Perlindungan Klasifikasi Manual, & Audit (`[D-25]`):**
  - Seluruh transisi status divalidasi dengan `CanTransition(fromStatus, toStatus)` (transisi tidak sah ditolak dengan `409 INVALID_TRANSITION`) dan selalu dicatat secara transaksional di `report_status_history`.
  - `ApplyAIClassification` hanya menerapkan hasil AI apabila laporan masih `SUBMITTED` dan `category_source IS NULL AND priority_source IS NULL`, sehingga hasil AI yang datang terlambat tidak pernah menimpa keputusan manual admin.
  - `PATCH /api/v1/admin/reports/{id}/classification` (`ADMIN`) mencatat setiap penetapan manual atau koreksi kategori/prioritas ke **`report_classification_changes`** (nilai lama, nilai baru, sumber, aktor, alasan wajib 3–500 karakter) **dan** **`report_status_history`**, menghitung ulang `response_due_at` & `resolution_due_at` (kalender 24/7 dari `created_at`), serta otomatis melepas assignment aktif dan mengembalikan status ke `DISPATCHED` apabila kategori laporan yang sedang `ASSIGNED`/`IN_PROGRESS` diubah.
- **Klaim Tugas Atomik & Penyelesaian Wajib Foto `AFTER`:**
  - `POST /api/v1/technician/tasks/{id}/claim` (`TECHNICIAN` / `Service.Claim`): mengunci baris teknisi (`SELECT ... FROM technicians WHERE id = $1 FOR SHARE`), memverifikasi teknisi aktif dan kecocokan spesialisasi (`UPDATE reports ... WHERE id = $2 AND status = 'DISPATCHED' AND location_category = $3`), serta membuat baris aktif di `report_assignments` dan `report_status_history` dalam satu transaksi. Teknisi dengan spesialisasi tidak cocok ditolak dengan `403 SPECIALIZATION_MISMATCH`; klaim ganda ditolak dengan `409 ALREADY_CLAIMED`.
  - `POST /api/v1/technician/tasks/{id}/start` (`TECHNICIAN` assignee): transisi `ASSIGNED → IN_PROGRESS`.
  - `POST /api/v1/technician/tasks/{id}/complete` (`TECHNICIAN` assignee): transisi `IN_PROGRESS → COMPLETED`, wajib memiliki minimal 1 lampiran foto `AFTER` (ditolak dengan `409 AFTER_PHOTO_REQUIRED` bila belum ada).
- **Endpoint Report Module:**
  - `POST /api/v1/reports` (`REPORTER`) — Buat laporan kerusakan (+foto `BEFORE` & GPS/catatan lokasi).
  - `GET /api/v1/reports` (`REPORTER` milik sendiri, `ADMIN` semua) — Daftar laporan dengan filter & paginasi.
  - `GET /api/v1/reports/{id}` (`REPORTER` pemilik, `ADMIN`, `TECHNICIAN` assignee/spesialisasi sesuai) — Detail laporan beserta lampiran, lokasi (`maps_url`), klasifikasi, dan SLA.
  - `GET /api/v1/reports/{id}/history` — Riwayat timeline status laporan.
  - `PATCH /api/v1/reports/{id}/location` (`REPORTER` pemilik, selama `SUBMITTED`/`NEEDS_REVIEW`) — Perbarui lokasi GPS atau catatan lokasi.
  - `GET /api/v1/admin/reports` & `GET /api/v1/admin/reports/{id}` (`ADMIN`) — Daftar & detail laporan untuk admin dengan filter lengkap (`status`, `ai_status`, `category`, `priority`, `q`, `from`, `to`, `sla_breached`).
  - `PATCH /api/v1/admin/reports/{id}/classification` (`ADMIN`) — Penetapan manual atau koreksi klasifikasi AI dengan alasan audit wajib.
  - `GET /api/v1/admin/reports/{id}/classification-changes` (`ADMIN`) — Riwayat audit perubahan klasifikasi laporan.
  - `POST /api/v1/admin/reports/{id}/reject`, `POST /api/v1/admin/reports/{id}/reassign`, `POST /api/v1/admin/reports/{id}/reopen` (`ADMIN`) — Aksi moderasi & siklus hidup laporan oleh admin.

---

## 11. Job Queue, Gemini Vision AI Analyzer, & Worker AI Runner (`internal/jobs` & `internal/analysis`)

- **Antrian Job PostgreSQL (`internal/jobs` — `[D-06]`):**
  - **Atomic Claim (`ClaimNext`):** Menggunakan `FOR UPDATE SKIP LOCKED` untuk mengklaim 1 job `QUEUED` yang `run_at <= now()`, memperbarui `status = 'PROCESSING'`, `locked_by = <worker_id>`, `locked_at = now()`, `lease_expires_at = now() + AI_JOB_LEASE`, dan `attempts = attempts + 1` secara atomik. Mencegah dua instance worker memproses job yang sama.
  - **Deduplication (`Enqueue`):** Menggunakan `ON CONFLICT (dedupe_key) DO NOTHING` (contoh: `ai:<report_id>:1`) sehingga job analisis untuk laporan yang sama tidak pernah terduplikasi.
  - **Fencing & Retry Exponential Backoff (`Complete` & `FailOrRetry`):** Setiap penyelesaian (`status = 'DONE'`) atau kegagalan memeriksa `WHERE id = $1 AND status = 'PROCESSING' AND locked_by = $2`. Jika gagal sementara (`!permanent`) dan `attempts < max_attempts`, job dikembalikan ke `status = 'QUEUED'` dengan backoff eksponensial `min(AI_RETRY_BASE * 2^(attempts-1), AI_RETRY_MAX)` (atau `Retry-After` upstream apabila lebih lama). Jika `permanent = true` atau `attempts >= max_attempts`, job ditandai `status = 'FAILED'` (`locked_by = NULL`, `lease_expires_at = NULL`) sehingga tidak pernah diproses ulang tanpa akhir.
  - **Stuck Job Reaper (`ReapStuck`):** Memulihkan job yang terjebak di `status = 'PROCESSING'` ketika `lease_expires_at < now()` (misalnya akibat container worker crash/OOM) menggunakan `FOR UPDATE SKIP LOCKED`.
- **Arsitektur Alur Analisis AI Asinkron (Phase 4):**
  1. Pelapor mengirim `POST /api/v1/reports` → API menyimpan laporan (`SUBMITTED`, `ai_status = 'PENDING'`) + lampiran + job `AI_ANALYSIS` (`QUEUED`) dalam 1 transaksi DB dan **langsung membalas `201 Created`** tanpa memanggil Gemini di jalur HTTP request.
  2. Container `worker` mengklaim job, memuat `description`, `location_note`, dan foto `BEFORE` bertipe `image/*` dari `/data/uploads` (tanpa data PII pelapor dan tanpa mengirim lampiran video).
  3. Berdasarkan `AI_PROVIDER`:
     - `mock`: menjalankan `analysis.MockAnalyzer` (deterministik lokal untuk pengembangan offline & unit test).
     - `gemini`: menjalankan `gemini.Analyzer` (`internal/analysis/gemini`) menggunakan SDK resmi `google.golang.org/genai` dengan model `GEMINI_MODEL` (default `gemini-3.8-flash`), `ResponseMIMEType: "application/json"`, `ResponseSchema` ketat, dan `SystemInstruction` berbahasa Indonesia.
  4. Output AI divalidasi oleh `analysis.ValidateResult`: `location_category` wajib `CLASSROOM` atau `PUBLIC_INFRASTRUCTURE`, `priority_score` wajib bilangan bulat `1..5`, serta `damage_summary` dan `priority_reason` wajib `5..1000` karakter.
  5. Jika valid, worker mencatat hasil di `ai_analyses` (`COMPLETED`) dan memanggil `report.Service.ApplyAIClassification` (`SUBMITTED → DISPATCHED`, dengan perlindungan anti-timpa klasifikasi manual Admin).
- **Kebijakan Error, Retry, & Fallback `NEEDS_REVIEW`:**
  - **Permanent Failure (0 Retry, langsung `FAILED` & laporan → `NEEDS_REVIEW`):**
    - `GEMINI_API_KEY` kosong (`CONFIG_ERROR`) — worker tetap hidup dan tidak crash saat startup maupun eksekusi job.
    - HTTP `401 Unauthorized` (`AUTH_ERROR`).
    - HTTP `403 Forbidden` (`AUTH_ERROR`, penyebab dicatat secara tersanitasi).
  - **Retryable Error (Exponential Backoff hingga `AI_MAX_ATTEMPTS`, lalu laporan → `NEEDS_REVIEW`):**
    - Timeout (`TIMEOUT`).
    - HTTP `429 Too Many Requests` (`RATE_LIMIT`), menghormati header `Retry-After` (detik maupun HTTP-date) pada `jobs.run_at`.
    - HTTP `5xx` atau kegagalan jaringan sementara (`NETWORK`).
    - Output Gemini tidak valid / gagal lolos `ValidateResult` (`INVALID_OUTPUT`).
    - Kegagalan membaca file foto dari shared volume (`PHOTO_READ`).
  - Laporan yang masuk `NEEDS_REVIEW` selalu memiliki `location_category = NULL` dan `priority_score = NULL` (tidak pernah diberi prioritas default `3`).
- **Cara Mengaktifkan Gemini di Docker Compose & Menjalankan Pengujian:**
  ```bash
  # 1. Isi di file .env lokal (jangan pernah commit key asli):
  #    AI_PROVIDER=gemini
  #    GEMINI_API_KEY=<isi_key_google_ai_studio_anda>
  #    GEMINI_MODEL=gemini-3.8-flash
  docker compose up -d --build worker

  # 2. Menjalankan seluruh unit test & race detector secara offline (tanpa kuota Gemini):
  go -C backend test -race ./...

  # 3. (Opsional) Menjalankan 1 integration test nyata ke Gemini API secara terkontrol:
  RUN_GEMINI_LIVE_TEST=1 GEMINI_API_KEY="<key_lokal>" GEMINI_MODEL="gemini-3.8-flash" \
    go -C backend test -v ./internal/analysis/gemini -run TestGeminiAnalyzerLiveIntegration
  ```

---

## 12. Telegram Bot Integration (`internal/telegram`, `internal/dispatch`, `internal/notification`)

- **Arsitektur Singleton Long Polling (`[D-07]`):**
  - Bot Telegram berjalan pada container `worker` menggunakan **Long Polling (`getUpdates`)**, tanpa Webhook dan tanpa dashboard/akun web teknisi.
  - Singleton dijaga oleh PostgreSQL session-level advisory lock (`pg_try_advisory_lock`) pada koneksi `*pgxpool.Conn` khusus, dengan offset tersimpan di tabel `telegram_state` (`id = 1`). Jika dua worker berjalan bersamaan, hanya satu instance yang memanggil `getUpdates` dan instance kedua otomatis mengambil alih saat instance pertama berhenti.
  - Seluruh error jaringan/HTTP dari Telegram API disensor otomatis (`/bot[REDACTED]`) sebelum ditulis ke log `slog` maupun kolom `notifications.last_error`.
- **Onboarding Teknisi Sekali Pakai (`[D-11]`):**
  - Admin membuat profil teknisi di `/admin` (tanpa akun web, status awal `PENDING_LINK`), lalu menekan **Buat Kode Aktivasi** (`POST /api/v1/admin/technicians/{id}/link-code`).
  - Sistem membangkitkan kode acak satu kali (`XXX-XXX-XX`), menyimpan hanya hash `SHA-256` dan masa berlaku (`TELEGRAM_LINK_CODE_TTL`, default `24h`) di database, lalu menampilkan perintah `/start KODE` satu kali kepada Admin.
  - Teknisi mengirim `/start KODE` lewat **DM pribadi** ke bot (pengiriman di grup publik ditolak). Sistem menautkan `telegram_user_id` & `telegram_private_chat_id`, mengubah status menjadi `ACTIVE`, dan langsung menghanguskan kode secara atomik agar tidak dapat dipakai ulang.
- **Konfigurasi Grup & Outbox Notifikasi (`[D-12]`):**
  - Masukkan Bot ke grup teknisi `Ruang Kelas` (`CLASSROOM`) dan `Infrastruktur Umum` (`PUBLIC_INFRASTRUCTURE`).
  - Perintah `/chatid` di dalam grup **hanya boleh dijalankan oleh admin grup yang berwenang** (`creator`, `administrator`, atau admin anonim grup; anggota biasa ditolak tanpa membocorkan `chat_id`).
  - Admin mendaftarkan `chat_id` grup di Dashboard Web Admin (`/admin` -> tab **Teknisi** -> **Konfigurasi Grup Telegram**, endpoint `/api/v1/admin/telegram-groups`) atau melalui variabel opsional `SEED_TG_*_CHAT_ID` + `/app/seed`.
  - Setiap laporan yang masuk status `DISPATCHED` di-enqueue ke tabel `notifications` (`dedupe_key` unik) dan dikirim asinkron oleh loop `outbox` (`FOR UPDATE SKIP LOCKED`, exponential backoff, `Retry-After`, serta reaper untuk baris `SENDING` yang menggantung). Kegagalan pengiriman Telegram **tidak pernah** mengubah atau merusak `reports.status`.
  - Pesan grup memuat kode tiket, prioritas, kategori, ringkasan kerusakan, lokasi, foto `BEFORE` (jika ada), serta tombol inline **Ambil/Terima Tugas**, **Lihat Lokasi di Google Maps** (bila GPS tersedia), dan **Lihat Detail**, tanpa "saran pemeriksaan awal" dan tanpa PII pelapor.
- **Alur Klaim Atomik, Update Status, & Foto `AFTER`:**
  - **Ambil/Terima Tugas** (`c:<report_uuid>`) memanggil `report.Service.Claim(..., ViaTelegram)` secara atomik di PostgreSQL (`FOR SHARE` teknisi aktif + `WHERE status='DISPATCHED' AND location_category=$spec`), memperbarui pesan grup, dan mengirim kartu kontrol tugas ke DM teknisi.
  - **Mulai Kerjakan** (`s:<report_uuid>`) memanggil `StartWorkByTechnician` (`ASSIGNED -> IN_PROGRESS`).
  - **Kirim Foto After** (`a:<report_uuid>`) menyimpan `pending_after_report_id` di PostgreSQL. Saat teknisi mengirim foto lewat DM, worker mengunduh file dengan batas `UPLOAD_MAX_BYTES` (5 MB), memvalidasi magic bytes (`JPEG/PNG/WebP`, menolak video/file palsu), menyimpannya ke `/data/uploads` dan `report_attachments` (`source='TELEGRAM'`), lalu mengirim pesan konfirmasi penyimpanan berhasil lengkap dengan tombol **Selesai**.
  - **Selesai** (`f:<report_uuid>`) memanggil `CompleteByTechnician` (`IN_PROGRESS -> COMPLETED`) yang menolak penyelesaian (`AFTER_PHOTO_REQUIRED`) apabila belum ada foto `AFTER` yang benar-benar tersimpan.
- **Cara Mengaktifkan Telegram Bot di Docker Compose:**
  ```bash
  # 1. Atur di file .env lokal (jangan commit token asli):
  #    TELEGRAM_ENABLED=true
  #    TELEGRAM_BOT_TOKEN=<token_botfather_anda>
  #    TELEGRAM_POLL_TIMEOUT=30s
  #    TELEGRAM_LINK_CODE_TTL=24h
  docker compose up -d --build
  ```

---

## 13. SLA 24/7 Scanner, Escalation Monitoring, & Notifikasi In-App (Phase 6)

- **Aturan SLA Kalender 24/7 (Default Resmi):**
  - Target waktu dihitung sejak `reports.created_at` (untuk respons dan penyelesaian) serta `reports.needs_review_at` (untuk tinjauan manual):
    - Prioritas 5 (Kritis): Respons `15m`, Penyelesaian `24h`
    - Prioritas 4 (Tinggi): Respons `1h`, Penyelesaian `48h`
    - Prioritas 3 (Sedang): Respons `4h`, Penyelesaian `72h`
    - Prioritas 1 dan 2 (Rendah / Sangat Rendah): Respons `12h`, Penyelesaian `120h`
    - Tinjauan Manual (`NEEDS_REVIEW`): `15m` (`SLA_MANUAL_REVIEW`)
    - Interval pemindaian Worker: `30s` (`SLA_SCAN_INTERVAL`)
  - Nilai durasi dapat diperpendek melalui variabel environment `SLA_*` khusus untuk pengujian/demo tanpa mengubah nilai default resmi di kode maupun `.env.example`.
- **SLA 24/7 Scanner (`internal/sla`, Worker role `sla`):**
  - Berjalan sebagai goroutine terpisah di container `worker` ketika `WORKER_ROLES` memuat `sla`, melakukan pemindaian awal segera saat startup (untuk pemulihan cepat setelah Worker restart) dan berulang setiap `SLA_SCAN_INTERVAL`.
  - Seluruh eskalasi dijalankan secara atomik dalam satu transaksi PostgreSQL menggunakan `FOR UPDATE OF r SKIP LOCKED`:
    1. **Manual Review SLA (`NEEDS_REVIEW` melewati `review_due_at`):** ditujukan ke grup aktif `ADMIN_ALERT`.
    2. **P5 Response SLA (`DISPATCHED`, P5 melewati `response_due_at`):** ditujukan ke grup aktif `ESCALATION` dengan fallback otomatis ke grup aktif `ADMIN_ALERT` (`[D-18]`).
    3. **P1-P4 Response SLA (`DISPATCHED`, P1-P4 melewati `response_due_at`):** ditujukan ke **kedua** grup aktif `ADMIN_ALERT` dan `TECHNICIAN_GROUP` sesuai `location_category`.
    4. **Resolution SLA (`DISPATCHED`, `ASSIGNED`, `IN_PROGRESS` melewati `resolution_due_at`):** ditujukan ke grup aktif `ADMIN_ALERT`, ditambah DM Telegram ke teknisi penanggung jawab pada status `ASSIGNED` dan `IN_PROGRESS` bila `telegram_private_chat_id` tersedia.
  - Apabila grup tujuan wajib belum terdaftar di Dashboard Admin, scanner mencatat `WARN` terstruktur (dengan cooldown deduplikasi log), **tidak** mengisi `*_escalated_at`, dan mencoba kembali pada siklus berikutnya.
  - Saat grup tujuan tersedia, scanner mengisi `*_escalated_at`, mencatat satu entri `report_status_history` (`actor_type = 'SYSTEM'`, status tidak berubah, catatan menyatakan eskalasi dimasukkan ke antrean notifikasi), dan memasukkan baris outbox idempoten ke tabel `notifications`.
  - Laporan berstatus `SUBMITTED`, `COMPLETED`, atau `REJECTED` tidak diproses sebagai pelanggaran SLA.
- **Alert Event-Driven & Ringkasan SLA Admin:**
  - `AI_FAILED` (saat laporan masuk `NEEDS_REVIEW`) mengirim alert ke `ADMIN_ALERT`; `CRITICAL_REPORT` (saat laporan diklasifikasikan P5 oleh AI maupun Admin) mengirim alert ke `ESCALATION` (fallback `ADMIN_ALERT`). Kedua event memakai outbox idempoten tanpa mengubah status laporan apabila pengiriman gagal.
  - Endpoint `GET /api/v1/admin/sla/summary` (khusus `ADMIN`, mendukung query `?from=&to=` berformat `RFC3339` atau `YYYY-MM-DD`) menyajikan ringkasan kepatuhan SLA keseluruhan dan per tingkat prioritas (`P5` hingga `P1`), terintegrasi bersama filter `SLA Terlewat` (`sla_breached=true`) dan indikator batas waktu di `/admin`.
- **Notifikasi In-App Pelapor (`[D-16]`):**
  - Endpoint `GET /api/v1/notifications` dan `POST /api/v1/notifications/{id}/read` bersifat terautentikasi dan terisolasi ketat per `recipient_user_id` (notifikasi milik pengguna lain mengembalikan `404 NOT_FOUND`).
  - Terintegrasi pada tab **Notifikasi** di `/reporter` dengan penghitung belum dibaca dan tombol **Tandai dibaca**.





