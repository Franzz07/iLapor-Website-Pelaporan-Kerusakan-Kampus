# Development Roadmap — Ilapor

> Status: **APPROVED Phase 0.** Satu phase = satu pekerjaan
> terukur; phase berikutnya hanya dimulai setelah persetujuan.

## 1. Ringkasan phase

```mermaid
flowchart LR
    P0["Phase 0 Discovery & Design"] --> P1["Phase 1 Foundation"]
    P1 --> P2["Phase 2 Backend & DB (mock AI)"]
    P2 --> P3["Phase 3 Frontend & Dashboard"]
    P3 --> P4["Phase 4 Gemini"]
    P4 --> P5["Phase 5 Telegram"]
    P5 --> P6["Phase 6 SLA, Notif, E2E"]
    P6 --> P7["Phase 7 ngrok Demo"]
```

| Phase | Hasil utama | Kriteria selesai | Butuh dari Anda |
|---|---|---|---|
| 0 | 6 dokumen desain (folder `docs/`) | **APPROVED** — seluruh keputusan D-01..D-25 final | Konfirmasi mulai Phase 1 |
| 1 | `git init`, struktur `frontend/` & `backend/`, Dockerfile multi-stage, `docker-compose.yml` (frontend, api, worker berbagi volume `uploads_data` `[D-07]`, postgres + healthcheck + volume), `.env.example`, `.gitignore`, `/healthz` & `/readyz`, proxy Next.js (`rewrites()` pilihan awal, fallback Route Handler streaming, margin timeout 60 dtk > backend 45 dtk `[D-04]`/`[D-23]`), README | `docker compose up` sehat; Postgres & backend privat; volume `uploads_data` terpasang di `api` & `worker`; health check OK via proxy; frontend terbuka | — |
| 2 | Migration skema (termasuk `report_classification_changes`, lease job, kolom SLA `NEEDS_REVIEW`), modul `auth`, `report`, `attachment`, `storage`, `technician`, `jobs` (retry/backoff + reaper `PROCESSING` + perlindungan AI terlambat `[D-06]`), `analysis` (mock), worker AI runner, endpoint API, `cmd/seed` idempotent tanpa reset password `[D-21]` | Migrasi dari DB kosong; uji wajib proxy Next.js (upload streaming, `Cookie`/`Set-Cookie`, margin timeout); klaim atomik (`FOR SHARE` + spesialisasi); audit koreksi admin; mock AI + `NEEDS_REVIEW` tanpa prioritas default; test lulus (`-race`) | — |
| 3 | UI pelapor (form + preview foto + GPS + riwayat + timeline + notif in-app `[D-16]`), dashboard admin (filter, antrean `NEEDS_REVIEW`, detail, koreksi klasifikasi dengan alasan & riwayat audit, retry, teknisi, grup), dashboard teknisi (tugas, klaim, mulai, foto After, selesai) | Alur lengkap via UI dengan mock AI; state loading/empty/error/success | — |
| 4 | Client Gemini (`analysis/gemini`), prompt terkelola + versi, structured output + validasi, retry/backoff + pemulihan job macet, fake client untuk test | Analisis nyata teks+foto berjalan; kegagalan → `NEEDS_REVIEW` (tanpa prioritas default); test tanpa API key | `GEMINI_API_KEY` di `.env` |
| 5 | Poller long polling (advisory lock singleton `[D-05]`), onboarding `/start KODE`, routing grup (Chat ID dari config/DB), pesan + tombol, klaim atomik (status+spesialisasi), DM detail, foto After via bot, outbox sender | Semua kriteria Phase 5 di panduan; tanpa "saran pemeriksaan awal" | `TELEGRAM_BOT_TOKEN`, 2 grup teknisi + grup admin/eskalasi, chat ID |
| 6 | SLA scanner kalender 24/7 (`[D-17]`) + SLA peninjauan manual `NEEDS_REVIEW` (`[D-22]`), eskalasi P5 dengan fallback ke grup admin (`[D-18]`), notifikasi in-app + Telegram, ringkasan SLA, 12+ skenario E2E | Semua skenario lulus dengan SLA dipersingkat; README diperbarui; tidak ada secret | Konfirmasi durasi demo |
| 7 | Panduan ngrok (**1 tunnel ke frontend** `[D-04]`), `PUBLIC_BASE_URL`, `COOKIE_SECURE=true`, checklist demo & shutdown | Akses dari perangkat lain via 1 tunnel; backend & DB tetap privat | ngrok terpasang & terautentikasi |

## 2. Rincian urutan implementasi (Phase 1–3)

**Phase 1**
1. `git init`, `.gitignore` (termasuk `.env`, `uploads/`, `node_modules/`, `.next/`).
2. `backend/`: `go mod init`, `cmd/api` (health), `cmd/worker` (loop kosong dengan `WORKER_ROLES` + graceful shutdown), `internal/config`, `internal/platform/{logging,httpx,database}`.
3. `frontend/`: Next.js + TS + Tailwind `[D-20]`, proxy `/api/*` → `http://api:8080` (`rewrites()` pilihan awal, fallback Route Handler streaming, margin timeout 60 dtk > backend 45 dtk `[D-04]`/`[D-23]`).
4. Dockerfile multi-stage (Go → image minimal non-root; Next.js standalone non-root), `.dockerignore`.
5. `docker-compose.yml`: `postgres` (healthcheck `pg_isready`, volume, **tanpa port publik**), `migrate` (one-shot), `api` (**tanpa port publik**, mount volume `uploads_data`), `worker` (1 container untuk demo, mount volume `uploads_data` yang sama `[D-07]`; peran Telegram poller dijaga advisory lock), `frontend` (satu-satunya port yang dipublikasikan).
6. README: prasyarat, `cp .env.example .env`, `docker compose up --build`, cek health lewat proxy.

**Phase 2** (urut berdasarkan dependensi)
1. Migration `000001_init` (semua tabel `schema-design.md`, termasuk `report_classification_changes` dan kolom lease `jobs`).
2. `auth` (register/login/logout/me, session, RBAC, rate limit login, cek `Origin`) + `cmd/seed` idempotent tanpa reset password admin yang sudah ada `[D-21]`.
3. `storage` (shared volume `uploads_data`) + `attachment` (validasi magic bytes, batas ukuran).
4. `report` (state machine, repository, service, perlindungan `ApplyAIClassification` dari overwrite klasifikasi manual, koreksi klasifikasi & audit `[D-25]`, handler create/list/detail/history/attachment/location).
5. `jobs` (SKIP LOCKED, lease, retry/backoff, reaper pemulihan `PROCESSING` `[D-06]`) + `analysis` (MockAnalyzer deterministik, validator) + worker AI runner.
6. `technician` + `telegram_groups` (API admin), klaim atomik (`SELECT technicians FOR SHARE` + `UPDATE reports` + `INSERT assignment & history` dalam 1 TX), start/after/complete via web.
7. Endpoint admin (classification + audit, retry, reject, reopen, reassign).
8. Test unit + integrasi + konkurensi klaim + uji wajib proxy Next.js (upload streaming, `Cookie`/`Set-Cookie`, margin timeout `[D-23]`).

**Phase 3**: layout & auth guard per role → halaman pelapor (termasuk notif in-app) → dashboard admin (termasuk antrean `NEEDS_REVIEW`, form koreksi dengan alasan wajib, dan riwayat audit klasifikasi) → dashboard teknisi → polish state UI.

## 3. Strategi testing per phase

| Phase | Pemeriksaan otomatis | Pemeriksaan manual |
|---|---|---|
| 1 | `gofmt -l`, `go vet`, `go build ./...`, `npm run lint`, `npm run build`, `docker compose config`, health check `curl` lewat proxy frontend | Buka frontend |
| 2 | + `go test -race ./...` (unit, integrasi DB test, konkurensi klaim + spesialisasi mismatch, reaper job `PROCESSING`, audit klasifikasi, uji upload & cookie via proxy Next.js) | `curl` contoh request |
| 3 | + `tsc --noEmit`, lint, build | Alur UI pelapor/admin/teknisi |
| 4 | + test fake Analyzer (sukses, timeout, 429, output invalid → `NEEDS_REVIEW` priority NULL) | 1–2 analisis nyata |
| 5 | + test routing, klaim bersamaan & salah spesialisasi, syarat foto After, formatter tanpa "saran pemeriksaan awal", parser callback, advisory lock poller; mock Telegram client | Bot di grup nyata |
| 6 | + 12+ skenario E2E dengan `Clock`/SLA kalender singkat (termasuk SLA `NEEDS_REVIEW` & fallback eskalasi ke grup admin) | Demo lokal penuh |
| 7 | Smoke test via 1 URL publik ngrok (login cookie, upload foto, GPS, detail) | Perangkat lain |

Test integrasi DB memakai Postgres dari Docker Compose (database `ilapor_test` terpisah) agar tidak menambah dependensi seperti testcontainers.

## 4. Skills yang dipakai per phase

| Phase | Skill (SKILL.md wajib dibaca sebelum phase) | Alasan |
|---|---|---|
| 0 | `go-services`, `golang-pro`, `go-concurrency-patterns`, `backend-security-coder`, `auth-implementation-patterns` | Struktur modul, worker & shutdown, keamanan data/API, opsi auth untuk keputusan D-02/D-03. |
| 1 | `docker`, `go-services`, `golang-pro` | Multi-stage, non-root, healthcheck, struktur cmd/internal, config. |
| 2 | `go-services`, `golang-pro`, `go-concurrency-patterns`, `backend-security-coder`, `security-owasp`, `auth-implementation-patterns` | API, worker, validasi upload, parameterized SQL, session & RBAC, rate limit. |
| 3 | `security-owasp`, `auth-implementation-patterns` | Cookie/CSRF/XSS di sisi frontend, guard per role. (Tidak ada skill khusus Next.js yang terpasang.) |
| 4 | `structured-output`, `prompt-engineering-patterns` | Schema output, validasi, retry; desain prompt multimodal. `agent-tool-builder`/`ai-agents-architect` **tidak dipakai** (bukan agent/tool calling). |
| 5 | `go-concurrency-patterns`, `go-services`, `backend-security-coder` | Long polling loop, klaim atomik, validasi callback. |
| 6 | `go-concurrency-patterns`, `golang-pro` | Ticker SLA tanpa duplikasi, test E2E dengan fake clock. |
| 7 | `docker`, `security-owasp` | DB tetap privat, header/cookie saat HTTPS publik. |
| semua | `context-window-management` | Hanya bila percakapan panjang perlu diringkas; bukan untuk kode aplikasi. |

## 5. Konflik antar skill yang ditemukan & resolusi usulan

| # | Konflik | Pilihan untuk proyek ini |
|---|---|---|
| K1 | `go-concurrency-patterns` (playbook, "Do's"): *"Prefer channels over mutexes when possible"* vs `go-services` (anti-pattern "Overusing Channels"): channel untuk komunikasi/sinyal, mutex untuk shared state, atomic untuk counter. | Ikuti **`go-services`**. Hampir semua koordinasi antar proses terjadi lewat PostgreSQL; channel hanya untuk sinyal shutdown/semaphore worker. |
| K2 | Contoh di playbook `go-concurrency-patterns` memakai `fmt.Printf` dan `time.Sleep`; `go-services/validations.md` menandainya (pakai `slog`, `select` + `time.After`/`ctx.Done()`). | Ikuti **`go-services` validations** — contoh playbook hanya ilustrasi. |
| K3 | `golang-pro` mencantumkan kapabilitas microservices, CQRS/event sourcing, DI `wire`, clean/hexagonal architecture; `go-services` menekankan "fight the urge to abstract"; Master Prompt mewajibkan Modular Monolith tanpa over-engineering. | Ikuti **Master Prompt + `go-services`**: package per domain, DI manual via constructor. Dari `golang-pro` dipakai praktiknya (error wrapping, context, `slog`, table-driven test, race detector). Catatan: `golang-pro` sendiri juga menyebut *"simplicity and readability over cleverness"*, jadi konfliknya pada cakupan kapabilitas, bukan prinsip. |
| K4 | `auth-implementation-patterns` menampilkan JWT access token pendek + refresh token, dan juga session-based; tidak memaksa salah satu. | Bukan konflik keras — menjadi keputusan `[D-03]` (rekomendasi session). |

## 6. Definisi "selesai" per phase (dilaporkan di akhir tiap phase)
1. Ringkasan pekerjaan 2. File dibuat/diubah 3. Cara menjalankan 4. Cara mengetes + hasil nyata 5. Sisa pekerjaan/risiko 6. Skill yang benar-benar dibaca & dipakai 7. Status siap review.
