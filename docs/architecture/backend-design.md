# Backend Design — Go Modular Monolith

> Status: **APPROVED Phase 0.**
> Mengacu pada keputusan final `[D-01]` sampai `[D-25]` di `system-design.md`.

## 1. Prinsip (dari skill yang dibaca)

Diambil dari `go-services` (`references/patterns.md`, `sharp_edges.md`, `validations.md`) dan `golang-pro`:

1. **Sederhana dan membosankan.** Package per domain, bukan per layer teknis; tidak ada framework DI, tidak ada CQRS/event sourcing.
2. **Dependency injection lewat constructor**, bukan variabel global package.
3. **Accept interfaces, return structs.** Interface kecil didefinisikan di sisi *konsumen* (mis. `analysis` mendefinisikan `Analyzer`, bukan package `gemini`).
4. **Context sebagai parameter pertama** untuk semua fungsi I/O; handler memakai `r.Context()`.
5. **Error dibungkus dengan konteks** (`fmt.Errorf("claim report %s: %w", id, err)`), dicek dengan `errors.Is/As`. Tidak ada `panic` di jalur normal.
6. **Logging terstruktur `log/slog`**, bukan `fmt.Print`. Tidak mencatat secret.
7. **HTTP client selalu punya timeout**, `resp.Body` selalu ditutup.
8. **Goroutine selalu punya jalur keluar** (`ctx.Done()`), `recover` di goroutine jangka panjang, graceful shutdown pada SIGINT/SIGTERM.
9. **Tidak memakai `time.Sleep`** untuk penjadwalan; gunakan `time.Ticker`/`time.After` + `select` dengan `ctx.Done()`.
10. **Table-driven tests**, `go vet`, `go test -race`.

## 2. Struktur folder (usulan)

```text
backend/
├── cmd/
│   ├── api/main.go          # HTTP server
│   ├── worker/main.go       # AI runner, job reaper, outbox, SLA scanner, Telegram poller
│   └── seed/main.go         # buat admin awal & grup awal (opsional) dari env [D-21]
├── internal/
│   ├── config/              # baca & validasi env (fail fast)
│   ├── platform/
│   │   ├── database/        # pgxpool, helper transaksi, advisory lock
│   │   ├── httpx/           # JSON response, error envelope, middleware (log, recover, request-id, security headers, origin check, body limit)
│   │   ├── logging/         # slog setup, redaksi field sensitif
│   │   └── clock/           # Clock interface (testable time)
│   ├── auth/                # user, password hash, session, middleware RBAC
│   ├── report/              # entitas laporan, state machine status, koreksi klasifikasi & audit, service, repository, handler HTTP
│   ├── attachment/          # validasi file (magic bytes, ukuran), metadata foto Before/After
│   ├── storage/             # interface Storage + LocalStorage (volume)
│   ├── analysis/            # Analyzer interface, MockAnalyzer, validator output AI, job handler AI
│   │   └── gemini/          # (Phase 4) client Gemini — implementasi Analyzer
│   ├── technician/          # teknisi, spesialisasi, kode tautan Telegram, handler admin
│   ├── dispatch/            # routing kategori → grup Telegram, pembuatan pesan tugas
│   ├── telegram/            # poller long polling (advisory lock), router update/callback, formatter pesan, client tipis Bot API
│   ├── notification/        # outbox: enqueue (dedupe), sender loop, retry/backoff
│   ├── sla/                 # kebijakan SLA kalender 24/7 dari config, hitung due date, scanner & eskalasi (termasuk NEEDS_REVIEW)
│   └── jobs/                # antrian job Postgres: Enqueue, ClaimNext (SKIP LOCKED + lease), Complete, Fail/Retry, ReapStuck
├── migrations/              # 000001_init.up.sql / .down.sql, dst. [D-08]
├── go.mod
└── Dockerfile
```

Sekitar 15 package — cukup untuk memisahkan tanggung jawab tanpa memecah kode menjadi puluhan file kecil (peringatan `go-services`).

## 3. Tanggung jawab modul & aturan dependensi

| Modul | Memiliki (owns) | Tidak boleh |
|---|---|---|
| `report` | Tabel `reports`, `report_status_history`, `report_classification_changes`, `report_assignments`; **satu-satunya tempat transisi status dan koreksi klasifikasi** (`Submit`, `ApplyAIClassification`, `AdminSetClassification`, `MarkNeedsReview`, `Claim`, `StartWork`, `Complete`, `Reject`, `Reopen`, `Reassign`). | Memanggil Telegram/Gemini langsung. |
| `attachment` | Validasi & metadata `report_attachments`; menulis file via `storage`. | Mengubah status laporan. |
| `analysis` | `ai_analyses`; menjalankan `Analyzer`; validasi output (enum, 1–5, panjang teks). Memanggil `report.ApplyAIClassification` lalu `dispatch` (atau menyimpan sebagai saran bila laporan sedang `NEEDS_REVIEW` `[D-24]`). | Menentukan grup Telegram. |
| `dispatch` | Aturan routing `location_category` → `telegram_groups`; menyusun isi pesan tugas (tanpa "saran pemeriksaan awal"); enqueue ke `notification`. | Mengirim HTTP ke Telegram sendiri. |
| `telegram` | Long polling (dijaga advisory lock), parsing update, validasi callback, onboarding; memanggil `report`/`technician` service untuk aksi. Client Bot API tipis. | Menulis SQL tabel laporan langsung. |
| `notification` | Tabel `notifications` (outbox), loop pengiriman, retry, dedupe. Memakai interface `Sender` (Telegram). | Logika bisnis laporan. |
| `technician` | `technicians`, `telegram_groups`, kode tautan onboarding. | — |
| `sla` | Kebijakan kalender 24/7 dari config; `DueDates(priority, createdAt)`; `ReviewDueAt(needsReviewAt)`; scanner pelanggaran & eskalasi (dengan fallback `ESCALATION` → `ADMIN_ALERT`) → `notification`. | Mengubah status laporan (hanya menandai `*_escalated_at`). |
| `jobs` | Tabel `jobs` generik: antrian, lease, retry/backoff, dan pemulihan job macet (`ReapStuck`). | Tahu isi payload bisnis. |
| `auth` | `users`, `sessions`, middleware `RequireRole`. | — |

```mermaid
flowchart TD
    subgraph entry["Entry points"]
        API["cmd/api"]
        WK["cmd/worker"]
    end
    API --> auth
    API --> report
    API --> attachment
    API --> technician
    API --> jobs
    WK --> analysis
    WK --> telegram
    WK --> notification
    WK --> sla
    WK --> jobs
    analysis --> report
    analysis --> dispatch
    telegram --> report
    telegram --> technician
    telegram --> attachment
    dispatch --> technician
    dispatch --> notification
    sla --> report
    sla --> notification
    attachment --> storage
    report --> platform["platform (db, clock, httpx)"]
```

Tidak boleh ada siklus import. Bila dua modul saling butuh, konsumen mendefinisikan interface kecil.

### Komunikasi antar modul
- **Dalam satu proses:** panggilan fungsi biasa melalui struct service yang diinjeksi di `main.go`.
- **Antar proses (api ↔ worker):** hanya lewat database:
  - `jobs` — API meng-enqueue `AI_ANALYSIS` dalam **transaksi yang sama** dengan insert laporan.
  - `notifications` — outbox; siapa pun (api/worker) bisa enqueue, hanya worker yang mengirim.
- **Transaksi:** service menerima `pgx.Tx`/`Querier` agar beberapa repository bisa ikut satu transaksi.

## 4. Desain Proxy Next.js ↔ Backend Go `[D-04]`, `[D-23]`

Semua traffic browser masuk ke Next.js pada satu origin (dan satu tunnel ngrok pada Phase 7). Backend Go dan PostgreSQL hanya dapat diakses dari jaringan internal Docker (`http://api:8080`).

### Persyaratan wajib proxy
1. **Upload foto (multipart/form-data):**
   - Body request harus di-*stream* langsung ke backend Go tanpa di-parse ulang oleh Next.js, dengan batas ukuran di sisi proxy minimal sama atau sedikit di atas batas backend (mis. backend `UPLOAD_MAX_FILES=3 × 5 MB + metadata` → proxy mengizinkan hingga **20 MB**).
   - Header `Content-Type` (termasuk boundary multipart) dan `Content-Length` diteruskan utuh.
2. **Session cookie (`Cookie` & `Set-Cookie`):**
   - Header `Cookie` dari browser diteruskan apa adanya ke backend Go.
   - Header `Set-Cookie` dari backend Go diteruskan apa adanya ke browser.
   - Backend Go mengeluarkan cookie **host-only** (tanpa atribut `Domain`), `Path=/`, `HttpOnly`, `SameSite=Lax`, dan `Secure` ketika `COOKIE_SECURE=true` (saat diakses via HTTPS ngrok).
3. **Konfigurasi timeout & margin:**
   - Backend Go `http.Server` ditetapkan: `ReadHeaderTimeout: 10s`, `ReadTimeout: 45s`, `WriteTimeout: 45s`, `IdleTimeout: 120s`.
   - Timeout proxy Next.js ditetapkan lebih besar dengan **margin 15 detik**: **60 detik** (`API_PROXY_TIMEOUT_MS=60000`), sehingga proxy tidak memutus koneksi sebelum backend mengembalikan respons error yang terstruktur.
   - Analisis AI tidak pernah berjalan di jalur HTTP (asinkron di worker), sehingga request `POST /api/v1/reports` hanya menunggu penyimpanan DB + tulis file.
4. **Header penerusan & keamanan:**
   - Proxy meneruskan `X-Forwarded-For`, `X-Forwarded-Proto`, `X-Forwarded-Host`, dan `Origin`.
   - Backend Go memvalidasi `Origin` pada method non-GET terhadap `APP_PUBLIC_ORIGINS` (perlindungan CSRF tambahan di atas `SameSite=Lax`).

### Opsi implementasi di Next.js `[D-23]`
- **Pilihan awal:** `rewrites()` di `next.config.ts` (`/api/:path*` → `${INTERNAL_API_URL}/api/:path*`) dengan konfigurasi timeout proxy (`experimental.proxyTimeout` bila didukung versi Next.js yang terpasang).
- **Fallback wajib:** Route Handler catch-all `app/api/[...path]/route.ts` yang meneruskan request via `fetch` streaming (`duplex: 'half'`) dengan `AbortSignal.timeout(60_000)`, meneruskan `Cookie`, `Set-Cookie`, dan `Content-Type` secara eksplisit.
- **Verifikasi wajib di Phase 1–2:** pengujian otomatis melalui proxy Next.js pada versi Next.js terpasang untuk membuktikan: (1) login & penerusan `Cookie`/`Set-Cookie`, (2) upload streaming 3 foto mendekati batas ukuran, (3) perilaku timeout sesuai margin proxy (60 dtk) > backend (45 dtk). Jika `rewrites()` gagal memenuhi salah satu syarat, langsung beralih ke Route Handler streaming.

## 5. Proses worker, multi-instance & antrian job `[D-05]`, `[D-06]`

### 5.1 Peran worker & batasan instance `[D-05]`
Satu codebase `cmd/worker` menjalankan 5 loop independen yang dikontrol oleh `WORKER_ROLES` (default: `ai,outbox,sla,reaper,telegram`).

| Loop | Aman multi-instance? | Mekanisme koordinasi | Interval default (env) |
|---|---|---|---|
| `ai` (AI job runner) | **Ya** | `FOR UPDATE SKIP LOCKED` + lease; konkurensi per instance via `WORKER_AI_CONCURRENCY` (default 2, semaphore channel) | poll 2 dtk |
| `reaper` (Job reaper) | **Ya** | Update bersyarat atas job `PROCESSING` yang `lease_expires_at < now()` | 30 dtk (demo: 10 dtk) |
| `outbox` (Notification sender) | **Ya** | `FOR UPDATE SKIP LOCKED` + lease, `dedupe_key` UNIQUE | poll 2 dtk |
| `sla` (SLA scanner) | **Ya** | `UPDATE ... WHERE *_escalated_at IS NULL RETURNING` | 30 dtk (demo: 5 dtk) |
| `telegram` (Long polling) | **Tidak — wajib 1 aktif** | **PostgreSQL advisory lock** (`pg_try_advisory_lock` pada koneksi khusus). Hanya instance pemegang lock yang memanggil `getUpdates`; instance lain tetap menjalankan peran lain. | long poll 30 dtk |

Untuk **demo lokal**, cukup jalankan **1 container worker** dengan seluruh peran aktif. Jika suatu saat beban AI meningkat, instance worker tambahan bisa dijalankan dengan `WORKER_ROLES=ai` (atau tetap semua peran — advisory lock otomatis mencegah poller ganda).

`cmd/worker/main.go`: `signal.NotifyContext(SIGINT, SIGTERM)` → jalankan loop aktif dalam `WaitGroup`/`errgroup` → tunggu selesai dengan timeout shutdown (mis. 15 detik).

### 5.2 Desain retry, perlindungan klasifikasi manual, & pemulihan job macet (`PROCESSING`) `[D-06]`

Setiap instance worker memiliki identitas unik saat start: `worker_id = "<hostname>-<pid>-<rand>"`.

1. **Claim job (`QUEUED → PROCESSING`):**
   - Ambil 1 job dengan `status = 'QUEUED' AND run_at <= now()` menggunakan `FOR UPDATE SKIP LOCKED`.
   - Set `status = 'PROCESSING'`, `attempts = attempts + 1`, `locked_by = $worker_id`, `locked_at = now()`, `lease_expires_at = now() + $AI_JOB_LEASE` (mis. `AI_TIMEOUT + 30s`, default 90 detik).
2. **Perlindungan keputusan klasifikasi manual (anti-overwrite hasil AI terlambat):**
   - Sebelum memanggil AI **dan** saat menyimpan hasil (`report.ApplyAIClassification`), cek kondisi laporan di dalam transaksi (`SELECT ... FOR UPDATE`).
   - `ApplyAIClassification` **hanya boleh menerapkan hasil** ke `reports` dan men-dispatch apabila `status = 'SUBMITTED'` **dan** belum diklasifikasikan secara manual (`category_source IS NULL AND priority_source IS NULL`).
   - Jika laporan sudah diklasifikasikan manual oleh admin (`category_source = 'ADMIN'` / `priority_source = 'ADMIN'`) atau sudah tidak `SUBMITTED` (mis. `DISPATCHED`, `REJECTED`): hasil AI yang datang terlambat **tidak boleh menimpa `reports`** dan tidak memicu dispatch ulang; job yang sudah tidak relevan ditandai `DONE` dengan aman (fencing `locked_by`), dan bila analisis sempat selesai, hasilnya hanya boleh tercatat di `ai_analyses` tanpa menyentuh `reports`.
   - Khusus retry AI pada laporan `NEEDS_REVIEW` (`[D-24]`): hasil sukses hanya disimpan di `ai_analyses` sebagai saran/prefill di UI admin; status laporan tetap `NEEDS_REVIEW` dan `reports.location_category`/`priority_score` tidak diubah oleh worker.
3. **Sukses (`PROCESSING → DONE`):**
   - Update job dengan *fencing check*: `WHERE id = $1 AND status = 'PROCESSING' AND locked_by = $worker_id`. Jika 0 baris (lease keburu diambil alih reaper), hasil tidak ditimpa.
4. **Gagal & retry dengan exponential backoff:**
   - Error diklasifikasikan:
     - **Transient** (timeout, HTTP 429, 5xx, error jaringan, atau output JSON rusak yang mungkin sementara): jika `attempts < max_attempts` (default `AI_MAX_ATTEMPTS=3`), kembalikan ke `status = 'QUEUED'`, `locked_by = NULL`, `lease_expires_at = NULL`, dan hitung:
       `run_at = now() + min(AI_RETRY_BASE * 2^(attempts-1), AI_RETRY_MAX) + jitter`
       (default `AI_RETRY_BASE=10s`, `AI_RETRY_MAX=120s`; dapat dipersingkat untuk demo).
     - **Permanent / percobaan habis (`attempts >= max_attempts`):** set job `status = 'FAILED'`, `last_error = ...`, lalu dalam transaksi yang sama panggil `report.MarkNeedsReview(reportID)` — **hanya jika laporan masih `SUBMITTED` dan belum diklasifikasikan manual** → `reports.ai_status = 'FAILED'`, `reports.status = 'NEEDS_REVIEW'`, set `review_due_at`, catat `report_status_history`, dan enqueue notifikasi `ADMIN_ALERT`.
5. **Pemulihan job terjebak di `PROCESSING` (Job Reaper):**
   - Skenario: container worker crash / OOM / mati mendadak saat sedang memanggil Gemini sehingga job tertinggal di `status = 'PROCESSING'`.
   - Loop `reaper` berjalan berkala mencari job dengan `status = 'PROCESSING' AND lease_expires_at < now()` (menggunakan `FOR UPDATE SKIP LOCKED`):
     - Jika `attempts < max_attempts`: kembalikan ke `status = 'QUEUED'`, `locked_by = NULL`, `lease_expires_at = NULL`, `run_at = now() + backoff`, `last_error = 'lease expired (worker crash/timeout)'`, dan tandai baris `ai_analyses` yang masih `PROCESSING` menjadi `FAILED (error_code = 'WORKER_TIMEOUT')`.
     - Jika `attempts >= max_attempts`: set job `status = 'FAILED'`, tandai `ai_analyses` menjadi `FAILED (WORKER_TIMEOUT)`, dan transisikan laporan ke `NEEDS_REVIEW` (hanya jika masih `SUBMITTED` & belum diklasifikasikan manual) + alert admin.
   - Mekanisme yang sama berlaku untuk outbox `notifications` yang macet di `SENDING` lewat `lease_expires_at`.

## 6. Klaim tugas atomik (konsistensi status + spesialisasi dalam satu transaksi)

Klaim tugas dari Telegram maupun dashboard web memakai fungsi service yang sama (`report.Claim(ctx, reportID, technicianID, via)`). Pemeriksaan teknisi aktif, kecocokan spesialisasi, perubahan status laporan, pembuatan assignment, dan pencatatan status history seluruhnya berjalan dalam **satu transaksi database**:

```sql
-- dalam satu transaksi
-- 1. Kunci baris teknisi (FOR SHARE) agar spesialisasi/status aktif tidak berubah selama transaksi klaim berlangsung
SELECT id, specialization, onboarding_status
  FROM technicians
 WHERE id = $1
   FOR SHARE;
-- Jika tidak ditemukan atau onboarding_status <> 'ACTIVE' → ErrTechnicianNotActive

-- 2. Update atomik memeriksa status DISPATCHED sekaligus kecocokan spesialisasi
UPDATE reports
   SET status = 'ASSIGNED',
       assigned_technician_id = $1,
       assigned_at = now(),
       updated_at = now()
 WHERE id = $2
   AND status = 'DISPATCHED'
   AND location_category = $3      -- specialization teknisi yang dikunci pada langkah 1
RETURNING id;

-- 3. Masih dalam transaksi yang sama (bila RETURNING 1 baris):
INSERT INTO report_assignments (report_id, technician_id, assigned_at, via)
VALUES ($2, $1, now(), $4);

INSERT INTO report_status_history (report_id, from_status, to_status, actor_type, actor_technician_id)
VALUES ($2, 'DISPATCHED', 'ASSIGNED', 'TECHNICIAN', $1);
```

Mengapa `FOR SHARE` pada `technicians`: mencegah *race condition* ketika admin mengubah spesialisasi atau menonaktifkan teknisi secara bersamaan saat teknisi tersebut menekan tombol klaim. Transaksi admin yang hendak melakukan `UPDATE technicians` akan menunggu transaksi klaim selesai (atau sebaliknya, transaksi klaim membaca nilai spesialisasi yang sudah diperbarui).

Penanganan saat `UPDATE reports` mengembalikan 0 baris:
- Baca kondisi aktual laporan (`status`, `location_category`) untuk mengembalikan error yang akurat tanpa membocorkan data yang tidak perlu:
  - Jika `location_category != technician.specialization` → `ErrSpecializationMismatch` (`403 SPECIALIZATION_MISMATCH`; di Telegram: *"Tugas ini khusus teknisi [Kategori], tidak sesuai spesialisasi Anda."*).
  - Jika `status != 'DISPATCHED'` → `ErrAlreadyClaimed` (`409 ALREADY_CLAIMED`; di Telegram: *"Tugas sudah diambil teknisi lain atau tidak lagi tersedia."*).
- Lapisan pengaman kedua di level database: partial unique index `report_assignments(report_id) WHERE released_at IS NULL`.

## 7. Koreksi klasifikasi admin & audit `[D-25]`

Fungsi `report.AdminSetClassification(ctx, reportID, adminUserID, req)` berjalan dalam satu transaksi:
1. `SELECT ... FOR UPDATE` laporan. Ditolak jika `status IN ('COMPLETED', 'REJECTED')`.
2. Validasi `location_category` ∈ {`CLASSROOM`, `PUBLIC_INFRASTRUCTURE`}, `priority_score` ∈ 1..5, dan `reason` tidak kosong (wajib diisi untuk audit).
3. Catat baris baru di `report_classification_changes` berisi nilai lama (`old_category`, `old_priority`, `old_category_source`, `old_priority_source`) dan nilai baru (`new_category`, `new_priority`, `ADMIN`), `changed_by_user_id`, dan `reason`.
4. Perbarui `reports`: `location_category`, `priority_score`, `category_source = 'ADMIN'`, `priority_source = 'ADMIN'`, hitung ulang `response_due_at` dan `resolution_due_at` dari `created_at` menggunakan kebijakan SLA untuk `priority_score` baru.
5. Penanganan status & riwayat:
   - **Dari `NEEDS_REVIEW`:** transisi ke `DISPATCHED`, set `dispatched_at = now()`, `ai_status` tetap `FAILED` (atau `SKIPPED` jika sebelumnya `PENDING`), tulis baris di `report_status_history` (`from: NEEDS_REVIEW, to: DISPATCHED, actor: ADMIN, note: reason`), dan enqueue dispatch Telegram ke grup kategori baru.
   - **Dari `SUBMITTED` (admin mendahului AI):** sama seperti di atas, set `ai_status = 'SKIPPED'`; job AI yang mungkin sedang berjalan akan diabaikan dengan aman oleh perlindungan §5.2.
   - **Dari `DISPATCHED` / `ASSIGNED` / `IN_PROGRESS`:**
     - Jika **kategori berubah**: jika ada assignment aktif, lepaskan (`released_at = now()`, `release_reason = 'category reclassified by admin'`), set `assigned_technician_id = NULL`, status menjadi `DISPATCHED`, tulis `report_status_history` (mencatat perpindahan kategori & alasan), edit pesan grup lama menjadi "Dipindahkan ke kategori lain", dan enqueue dispatch baru ke grup kategori baru.
     - Jika **hanya prioritas berubah** (status tetap): tulis baris audit di `report_status_history` (`from_status = status, to_status = status, actor: ADMIN, note: "Prioritas diubah X→Y: <alasan>"`) agar seluruh perubahan terlihat dalam timeline laporan, serta kirim alert bila berubah menjadi Prioritas 5.

## 8. Penutupan laporan wajib foto After

`report.Complete` di dalam transaksi:
1. `SELECT ... FOR UPDATE` laporan, pastikan status `IN_PROGRESS` dan teknisi = assignee.
2. Pastikan ada `report_attachments` dengan `kind = 'AFTER'` untuk laporan tsb; jika tidak → `ErrAfterPhotoRequired`.
3. Update status `COMPLETED`, `completed_at`, catat `report_status_history`, enqueue notifikasi pelapor (in-app) & pembaruan pesan grup.

## 9. Integrasi eksternal di balik interface

```go
// internal/analysis
type Analyzer interface {
    Analyze(ctx context.Context, in Input) (Result, error)
}
// Implementasi: MockAnalyzer (Phase 2), gemini.Client (Phase 4). Dipilih via env AI_PROVIDER=mock|gemini.

// internal/notification
type Sender interface {
    Send(ctx context.Context, msg Message) (SentRef, error)
}

// internal/storage
type Storage interface {
    Put(ctx context.Context, key string, r io.Reader) error
    Open(ctx context.Context, key string) (io.ReadCloser, error)
}
// LocalStorage memakai named volume Docker Compose yang sama (uploads_data:/data/uploads)
// pada service api dan worker agar worker dapat membaca foto Before & api dapat menyajikan foto After [D-07].
```

Implementasi Phase 4 (`internal/analysis/gemini`) menggunakan SDK resmi `google.golang.org/genai` pada mode `BackendGeminiAPI` dengan structured output JSON (`ResponseMIMEType: "application/json"` + `ResponseSchema`), retry internal SDK dinonaktifkan (`Attempts: 1`) agar antrian job PostgreSQL mengendalikan backoff & `Retry-After` sepenuhnya, serta model default `gemini-3.8-flash` yang dapat diubah melalui `GEMINI_MODEL`. Error konfigurasi/autentikasi (`GEMINI_API_KEY` kosong, HTTP `401`, HTTP `403`) ditandai sebagai *permanent failure* (`NEEDS_REVIEW` tanpa retry), sedangkan timeout, HTTP `429` (menghormati `Retry-After`), HTTP `5xx`, kegagalan baca foto, dan output AI tidak valid mengikuti mekanisme retry antrian.

## 10. Konfigurasi (env) — nama usulan, tanpa nilai rahasia

| Variabel | Keterangan |
|---|---|
| `APP_ENV`, `HTTP_ADDR`, `APP_PUBLIC_ORIGINS` | mode, alamat listen (`:8080`), daftar origin yang diizinkan untuk cek CSRF |
| `DATABASE_URL` | koneksi Postgres (rahasia) |
| `SESSION_SECRET`, `SESSION_TTL`, `COOKIE_SECURE` | sesi & flag cookie |
| `UPLOAD_DIR`, `UPLOAD_MAX_BYTES`, `UPLOAD_MAX_FILES` | direktori storage foto (mount volume `uploads_data` bersama antara `api` dan `worker`), default 5 MB, maks 3 |
| `INTERNAL_API_URL`, `API_PROXY_TIMEOUT_MS` | konfigurasi proxy Next.js (default `http://api:8080`, `60000`; margin 15 dtk di atas timeout backend 45 dtk) |
| `WORKER_ROLES`, `WORKER_AI_CONCURRENCY` | peran worker aktif & jumlah goroutine AI |
| `AI_PROVIDER`, `AI_TIMEOUT`, `AI_MAX_ATTEMPTS`, `AI_RETRY_BASE`, `AI_RETRY_MAX`, `AI_JOB_LEASE` | provider (`mock`/`gemini`), retry & pemulihan job |
| `GEMINI_API_KEY`, `GEMINI_MODEL` | API key Gemini khusus proses `worker` (rahasia, tidak boleh di-log/commit) & nama model multimodal (default `gemini-3.8-flash`) |
| `TELEGRAM_ENABLED`, `TELEGRAM_BOT_TOKEN`, `TELEGRAM_POLL_TIMEOUT` | Phase 5 |
| `SLA_P5_RESPONSE`, `SLA_P5_RESOLUTION`, … `SLA_P1_*` | durasi kalender 24/7 (`15m`, `24h`, `48h`, `72h`, `120h`; dapat dipersingkat untuk demo) |
| `SLA_MANUAL_REVIEW` | konfigurasi awal peninjauan manual `NEEDS_REVIEW` (default `15m`, dapat diubah untuk demo; bukan klaim SLA resmi kampus) |
| `SLA_SCAN_INTERVAL`, `JOB_REAPER_INTERVAL` | interval scanner & reaper |
| `PUBLIC_BASE_URL` | opsional, tautan web di Telegram (Phase 7) |
| `SEED_ADMIN_EMAIL`, `SEED_ADMIN_PASSWORD` | hanya untuk `cmd/seed` (idempotent, password di-hash, tidak mereset password admin yang sudah ada `[D-21]`) |
| `SEED_TG_CLASSROOM_CHAT_ID`, `SEED_TG_INFRA_CHAT_ID`, `SEED_TG_ADMIN_CHAT_ID`, `SEED_TG_ESCALATION_CHAT_ID` | opsional, inisialisasi awal tabel `telegram_groups` lewat `cmd/seed` (idempotent, tidak di-hardcode di kode) |

## 11. Strategi testing backend

| Level | Cakupan | Alat |
|---|---|---|
| Unit | state machine transisi status, validator output AI, validator input laporan, kalkulasi backoff retry, kalkulasi SLA kalender 24/7, formatter pesan Telegram (assert tidak ada "saran pemeriksaan awal"), parser callback data | `testing`, table-driven |
| Repository/integration | migrasi dari DB kosong, `cmd/seed` idempotent (tidak mereset password), insert/list laporan, klaim atomik (`FOR SHARE` + spesialisasi mismatch), audit perubahan klasifikasi, outbox dedupe, job `SKIP LOCKED` + lease + reaper pemulihan `PROCESSING` | Postgres test (`ilapor_test`) |
| Konkurensi | 10 goroutine mengklaim laporan yang sama → tepat 1 sukses; klaim bersamaan dengan perubahan spesialisasi teknisi; 2 worker menjalankan job queue bersamaan → tiap job diproses sekali | `go test -race` |
| HTTP & Proxy | handler + middleware (auth, role, validasi, upload magic bytes, CSRF origin); uji wajib proxy Next.js (upload streaming, `Cookie`/`Set-Cookie`, margin timeout) | `httptest`, curl/test |
| Worker | AI sukses → DISPATCHED; hasil AI terlambat tidak menimpa klasifikasi manual admin; AI gagal sementara → retry backoff; retry habis → `NEEDS_REVIEW` (priority NULL); job macet `PROCESSING` → dipulihkan reaper; eskalasi P5 fallback ke `ADMIN_ALERT` | Fake `Analyzer`, fake `Sender`, fake `Clock` |
| E2E (Phase 6) | 12+ skenario di panduan termasuk koreksi klasifikasi & SLA manual review | skrip API + fake Telegram, SLA singkat |

Pemeriksaan wajib per phase: `gofmt -l`, `go vet ./...`, `go test -race ./...`.
