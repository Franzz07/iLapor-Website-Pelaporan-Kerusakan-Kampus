# Ilapor — Campus Facility Reporting System

Sistem pelaporan kerusakan fasilitas kampus berbasis **Modular Monolith** (Next.js + TypeScript, Go API & Background Worker, PostgreSQL, Gemini AI, dan Telegram Bot).

> **Status Saat Ini:** Phase 1 — Project Foundation (fondasi monorepo, Docker Compose, proxy satu origin `/api/*`, health/readiness check, dan shared volume penyimpanan foto).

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
│   │   ├── analysis/               # (Phase 2/4) Mock AI & Gemini Analyzer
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
   - Pada Phase 1, `GEMINI_API_KEY` dan `TELEGRAM_BOT_TOKEN` dibiarkan kosong.
   - Logger backend (`internal/platform/logging`) secara otomatis menyensor atribut sensitif (`password`, `secret`, `token`, `api_key`, `database_url`, `cookie`) menjadi `[REDACTED]`.

---

## 4. Arsitektur Jaringan, Proxy Next.js, & Shared Volume

- **Satu Origin (`[D-04]`, `[D-23]`):** Hanya container `frontend` yang mempublikasikan port ke host (`${FRONTEND_PORT:-3000}:3000`). Browser hanya mengakses `/api/*` pada origin frontend.
- **Next.js Proxy (`rewrites()`):** `frontend/next.config.ts` meneruskan `/api/:path*` ke `${INTERNAL_API_URL}/api/:path*` (`http://api:8080/api/:path*`) di jaringan Docker `app_network`, dengan `experimental.proxyTimeout` **60 detik** (`API_PROXY_TIMEOUT_MS=60000`, margin 15 detik di atas timeout baca/tulis backend Go **45 detik**).
  - *Catatan Evaluasi `rewrites()` vs Route Handler:* `rewrites()` bawaan Next.js meneruskan stream body (`multipart/form-data`) serta header `Cookie`/`Set-Cookie` secara transparan. Namun, aturan `rewrites()` dievaluasi saat `next build` (sehingga perubahan `INTERNAL_API_URL` memerlukan build arg/rebuild image). Jika pada Phase 2 dibutuhkan perubahan target URL murni saat runtime tanpa rebuild atau kontrol header khusus per-route, kita dapat beralih ke fallback Route Handler streaming `src/app/api/[...path]/route.ts` sesuai `[D-23]`.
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
