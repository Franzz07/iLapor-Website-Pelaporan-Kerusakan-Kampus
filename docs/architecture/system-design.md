# System Design — Ilapor (Campus Facility Reporting System)

> Status: **APPROVED Phase 0.**
> Seluruh keputusan `[D-01]` sampai `[D-25]` di bagian 10 telah disetujui dan menjadi acuan implementasi mulai Phase 1.

## Riwayat revisi

| Revisi | Tanggal | Perubahan |
|---|---|---|
| Draft awal | 2026-11-21 | Dokumen Phase 0 pertama. |
| Revisi 1 | 2026-11-21 | Detail proxy Next.js (upload, cookie, timeout) `[D-04]`/`[D-23]`; retry & pemulihan job macet `[D-06]`; batasan singleton hanya untuk Telegram poller `[D-05]`; klaim memeriksa status + spesialisasi; gap notifikasi pelapor `[D-16]`; eskalasi ke grup admin fasilitas via konfigurasi `[D-18]`; `NEEDS_REVIEW` tanpa prioritas default + SLA peninjauan manual `[D-22]`, `[D-24]`; SLA kalender `[D-17]`; audit koreksi klasifikasi admin `[D-25]`. |
| Final (Approved) | 2026-11-21 | Perlindungan klasifikasi manual dari hasil AI terlambat; penguncian baris teknisi (`FOR SHARE`) saat klaim; margin timeout proxy vs backend; shared named volume `uploads_data` antara `api` & `worker` `[D-07]`; `cmd/seed` idempotent tanpa reset password `[D-21]`; penegasan D-17, D-22, D-23, D-16; seluruh D-01..D-25 disetujui. |

## 1. Sumber requirement

| Sumber | Isi penting |
|---|---|
| `Proposal-Akhir-Proyek-Aplikasi_Pelaporan.pdf` | Latar belakang ITSM, survei (apatisme pelaporan, ekspektasi SLA, kebutuhan transparansi status), 2 spesialisasi teknisi, routing Telegram dinamis, alur kerja, matriks SLA, eskalasi P5 ke Kepala Unit Sarpras, evaluasi SLA mingguan. |
| `Panduan_Prompt_AGY_Campus_Reporting.md` | Master Prompt, aturan arsitektur/bisnis/Telegram/AI, phase 0–7, checklist. |
| Review Phase 0 (pengguna) | 9 poin revisi yang dituangkan di Revisi 1. |

### Kondisi repository saat Phase 0
- Belum ada kode, README, konfigurasi, maupun repository Git.
- Isi: dokumen panduan + proposal PDF + folder `docs/` (hasil Phase 0).
- Toolchain: Go 1.27.4 (di `go.mod` & `Dockerfile`; binary host WSL `go1.23.0` dengan `GOTOOLCHAIN=auto`), Node.js v24.18.0 + npm, Docker 28.5.2 / Docker Compose v5.5.1.

## 2. Gap terhadap proposal (tercatat, disengaja untuk MVP)

| Topik | Proposal | MVP demo | Status |
|---|---|---|---|
| Pengiriman ke grup | "pesan webhook dikirim ke grup" | Bot memakai **Long Polling** (`getUpdates`); pengiriman ke grup memakai `sendMessage`. | Disesuaikan dengan Master Prompt. |
| **Notifikasi pelapor** | Notifikasi otomatis via **Telegram/WhatsApp** | **Hanya notifikasi di dalam aplikasi** (timeline status + daftar notifikasi in-app). | **Belum diimplementasikan pada MVP** `[D-16]`. Telegram pelapor = kandidat pengembangan lanjutan; WhatsApp di luar scope. |
| Penerima eskalasi P5 | Telegram Kepala Unit Sarpras | Chat eskalasi dikonfigurasi; bila belum ada, **grup admin fasilitas** dipakai sebagai target sementara `[D-18]`. | Disesuaikan untuk demo. |
| Kanal pelapor | Web/Mobile | Website responsif (browser ponsel). | Tidak ada aplikasi native. |
| Status | "Sedang Dikerjakan", "Selesai/Closed" | Lifecycle rinci (lihat `docs/workflows/system-workflow.md`). | Mendukung pencatatan waktu SLA. |
| Evaluasi SLA mingguan | Laporan performa mingguan | Ringkasan SLA di dashboard admin (filter rentang tanggal). | Tanpa laporan terjadwal otomatis. |

## 3. Tujuan & non-tujuan

**Tujuan:** pelapor mengirim laporan (deskripsi + foto + GPS) → disimpan → dianalisis AI secara asinkron → diteruskan ke grup Telegram teknisi sesuai kategori → teknisi klaim, kerjakan, unggah foto After → laporan selesai → status terlihat oleh pelapor & admin, SLA dipantau.

**Non-tujuan (demo mahasiswa):** high availability, microservices, Kubernetes, SSO kampus, aplikasi mobile native, WhatsApp, hosting permanen, kalender hari kerja/libur.

## 4. Gambaran arsitektur (Modular Monolith)

```mermaid
flowchart LR
    subgraph Internet
        B["Browser pelapor/admin/teknisi"]
        TG["Aplikasi Telegram teknisi"]
        NG["ngrok (Phase 7, 1 tunnel)"]
    end

    subgraph Host["Laptop (WSL + Docker Compose)"]
        FE["frontend: Next.js + TS (satu-satunya port yang dipublikasikan)"]
        subgraph Internal["Jaringan internal Docker"]
            API["api: Go (cmd/api)"]
            WK["worker: Go (cmd/worker)"]
            DB[("PostgreSQL")]
            VOL[("Volume uploads")]
        end
    end

    GEM["Gemini API"]
    TGAPI["Telegram Bot API"]

    B --> NG --> FE
    FE -->|"proxy /api/* (D-04, D-23)"| API
    API --> DB
    API --> VOL
    WK --> DB
    WK --> VOL
    WK -->|"keluar: analisis teks+foto"| GEM
    WK -->|"keluar: sendMessage / getUpdates"| TGAPI
    TGAPI <--> TG
```

Prinsip:
1. **Satu codebase Go, dua entry point** `[D-05]`: `cmd/api` (HTTP) dan `cmd/worker` (AI job runner, Telegram poller, notification outbox, SLA scanner, job reaper).
2. **API dan worker hanya berkomunikasi lewat PostgreSQL** (tabel `jobs` dan `notifications`) `[D-06]`.
3. **Hanya frontend yang dipublikasikan.** Backend Go dan PostgreSQL tidak punya port publik; worker hanya melakukan koneksi *keluar* ke Gemini dan Telegram (Long Polling tidak butuh URL publik).
4. **Layanan eksternal di balik interface kecil** (`Analyzer`, `TelegramClient`, `Storage`) dengan mock/fake sejak awal.
5. **Rahasia hanya di `.env` lokal**; `.env.example` tanpa nilai rahasia; Chat ID Telegram adalah konfigurasi, bukan konstanta di kode.

## 5. Komponen

| Komponen | Teknologi | Tanggung jawab |
|---|---|---|
| frontend | Next.js (App Router) + TypeScript, Tailwind `[D-20]` | UI pelapor/admin/teknisi; **proxy same-origin `/api/*` ke backend** `[D-04]`. Tidak menyimpan secret. |
| api | Go, `net/http` `[D-09]`, `pgx` `[D-08]` | REST API, autentikasi/otorisasi, validasi input, upload foto, state machine status, enqueue job AI. Bisa >1 instance (stateless; sesi di DB). |
| worker | Go (codebase sama) | Peran terpisah yang bisa dinyalakan/dimatikan per instance (lihat §6). |
| PostgreSQL | PostgreSQL 16 (usulan) | Sumber kebenaran: data, antrian job, outbox, riwayat status, audit klasifikasi. |
| Storage foto | Volume Docker via interface `Storage` `[D-07]` | File foto Before/After; DB hanya metadata. |
| Gemini | Gemini API (model dari dokumentasi resmi di Phase 4) | `damage_summary`, `priority_score`, `location_category`, `priority_reason`. |
| Telegram | Bot API, Long Polling | Pesan tugas ke grup, tombol, onboarding, aksi teknisi, eskalasi. |

## 6. Peran worker & batasan instance `[D-05]`

| Peran worker | Aman multi-instance? | Mekanisme |
|---|---|---|
| AI job runner | **Ya** | `FOR UPDATE SKIP LOCKED` + lease; tiap job hanya diproses satu worker. Konkurensi per instance via `WORKER_AI_CONCURRENCY`. |
| Notification sender (outbox) | **Ya** | `SKIP LOCKED` + lease, `dedupe_key` UNIQUE. |
| SLA scanner | **Ya** | Penandaan eskalasi dengan `UPDATE ... WHERE *_escalated_at IS NULL RETURNING` (hanya satu instance yang "menang"). |
| Job reaper (pemulihan job macet) | **Ya** | Update bersyarat atas lease kedaluwarsa. |
| **Telegram Long Polling** | **Tidak — wajib tepat satu** | Telegram menolak `getUpdates` paralel untuk token yang sama. Dijaga dengan **PostgreSQL advisory lock** (`pg_try_advisory_lock`): hanya instance pemegang lock yang menjalankan poller; instance lain tetap memproses AI/outbox/SLA. |

Untuk **demo: satu container worker dengan semua peran aktif**. Peran diatur env: `WORKER_ROLES=ai,outbox,sla,reaper,telegram` (default semua).

## 7. Alur data utama (ringkas)

Detail lengkap di `docs/workflows/system-workflow.md`.

```mermaid
sequenceDiagram
    autonumber
    participant P as Pelapor (Web)
    participant F as Next.js proxy
    participant A as API
    participant D as PostgreSQL
    participant W as Worker
    participant G as Gemini
    participant T as Telegram
    participant K as Teknisi

    P->>F: POST /api/v1/reports (multipart, cookie sesi)
    F->>A: diteruskan apa adanya (stream body, header Cookie)
    A->>D: TX: report SUBMITTED + attachment + history + job AI
    A-->>F: 201 Created
    F-->>P: 201 Created
    W->>D: claim job (SKIP LOCKED, lease)
    W->>G: analisis deskripsi + foto
    alt AI sukses & valid
        W->>D: kategori/prioritas/due SLA, status DISPATCHED, outbox
        W->>T: sendMessage ke grup sesuai kategori
    else AI gagal setelah retry
        W->>D: ai_status FAILED, status NEEDS_REVIEW (tanpa prioritas), alert admin
        Note over D: Admin menetapkan kategori & prioritas manual → DISPATCHED (tercatat di history & audit)
    end
    K->>T: klik "Ambil/Terima Tugas"
    T->>W: callback_query (long polling)
    W->>D: UPDATE atomik: status DISPATCHED AND kategori = spesialisasi teknisi
    W->>T: edit pesan grup + DM detail ke teknisi
    K->>T: foto After + "Selesai"
    W->>D: COMPLETED (ditolak bila belum ada foto After)
```

## 8. Keamanan (ringkas)

Mengacu `backend-security-coder`, `auth-implementation-patterns` (detail di Phase 2/3):
- Parameterized query saja; validasi input allowlist; tipe file dari *magic bytes*.
- Password di-hash; cookie sesi `HttpOnly`, `SameSite=Lax`, `Path=/`, **tanpa atribut `Domain`** (host-only untuk origin publik), `Secure` saat diakses lewat HTTPS (ngrok) via `COOKIE_SECURE=true`.
- CSRF: same-origin + `SameSite=Lax` + validasi header `Origin` terhadap allowlist `APP_PUBLIC_ORIGINS` untuk method non-GET.
- RBAC + kepemilikan resource; file disajikan via endpoint terotorisasi.
- Header `X-Forwarded-*` hanya dipercaya dari proxy frontend (jaringan internal).
- Callback Telegram divalidasi (teknisi terdaftar, aktif, spesialisasi cocok).
- Secret tidak pernah dicatat di log; data pribadi pelapor tidak dikirim ke Gemini.

## 9. Risiko teknis & mitigasi

| # | Risiko | Mitigasi |
|---|---|---|
| R1 | Dua teknisi klaim bersamaan / teknisi salah spesialisasi / race condition perubahan spesialisasi | Dalam satu transaksi: kunci baris teknisi (`SELECT ... FOR SHARE`), pastikan `ACTIVE`, lalu `UPDATE reports ... WHERE status='DISPATCHED' AND location_category = technicians.specialization` + partial unique index assignment aktif; test konkuren `-race`. |
| R2 | Gemini timeout/rate limit/output invalid atau datang terlambat | Laporan tersimpan dulu; retry terbatas dengan backoff; habis → `NEEDS_REVIEW` (tanpa prioritas default) + alert admin. Hasil AI terlambat tidak dapat menimpa keputusan manual admin (`ApplyAIClassification` hanya berlaku jika status `SUBMITTED` dan belum diklasifikasikan manual). |
| R3 | Worker mati saat job `PROCESSING` | Lease (`lease_expires_at`) + reaper mengembalikan job ke antrian atau menandai gagal bila percobaan habis; *fencing* `locked_by` mencegah worker lama menimpa hasil. |
| R4 | `getUpdates` paralel (409 Conflict) | Poller dijaga advisory lock — hanya satu instance aktif. |
| R5 | Notifikasi ganda | Outbox `dedupe_key` UNIQUE; eskalasi ditandai `*_escalated_at`. Telegram tidak idempoten: jika worker mati tepat setelah kirim dan sebelum menandai `SENT`, pesan bisa terkirim dua kali (at-least-once, jendela kecil — diterima untuk demo). |
| R6 | Prioritas AI salah | AI = rekomendasi; admin dapat mengoreksi kapan pun sebelum `COMPLETED`, tercatat di audit `[D-25]`. |
| R7 | GPS ditolak / tidak akurat | Catatan lokasi manual `[D-14]`; simpan akurasi. |
| R8 | Proxy Next.js memotong upload/timeout/cookie | Desain proxy §4 backend-design (margin timeout proxy 60 dtk > backend 45 dtk) + uji wajib upload streaming, `Cookie`/`Set-Cookie`, dan timeout di Phase 1–2; fallback Route Handler streaming `[D-23]`. |
| R9 | File berbahaya / besar | Batas ukuran di proxy & backend, cek magic bytes, `nosniff`. |
| R10 | Bot tidak bisa DM teknisi yang belum `/start` | Onboarding wajib lewat DM bot `[D-11]`. |
| R11 | Zona waktu | `timestamptz` UTC, tampilan `Asia/Jakarta`, `Clock` diinjeksi untuk test. |
| R12 | Laporan `NEEDS_REVIEW` terlupakan | SLA peninjauan manual (konfigurasi awal 15 mnt, configurable) + alert admin saat terlewati `[D-22]`. |

## 10. Daftar keputusan (Final — Disetujui)

Legenda status: ✅ disetujui · ✅✏️ disetujui dengan revisi/penyempurnaan.

| ID | Topik | Keputusan Final | Status |
|---|---|---|---|
| D-01 | Struktur repo | Monorepo `frontend/`, `backend/`, `docs/`; `git init` di Phase 1. | ✅ |
| D-02 | Identitas pelapor | Akun email + password, registrasi mandiri (role selalu `REPORTER`). | ✅ |
| D-03 | Mekanisme sesi | Session server-side di PostgreSQL + cookie `HttpOnly` (token disimpan sebagai hash). | ✅ |
| D-04 | Topologi akses | Satu origin melalui proxy Next.js; satu tunnel ngrok ke frontend; backend & PostgreSQL tidak diekspos. Proxy mendukung upload streaming, meneruskan `Cookie`/`Set-Cookie`, dengan margin timeout proxy (60 dtk) > backend (45 dtk). | ✅✏️ |
| D-05 | Proses Go | 2 entry point (`api`, `worker`). Batas satu instance **hanya untuk peran Telegram poller** (advisory lock); AI/outbox/SLA/reaper aman multi-instance. Demo: 1 container worker semua peran. | ✅✏️ |
| D-06 | Antrian job | PostgreSQL `SKIP LOCKED` + lease, retry exponential backoff (`AI_MAX_ATTEMPTS`), reaper untuk job macet `PROCESSING`. Job AI yang datang terlambat setelah klasifikasi manual diabaikan dengan aman. | ✅✏️ |
| D-07 | Penyimpanan foto | Filesystem via interface `Storage`, menggunakan **named volume Docker Compose yang sama** (`uploads_data`) yang di-mount ke `api` dan `worker`. | ✅✏️ |
| D-08 | Akses DB & migrasi | `pgx/v5` + SQL manual + `golang-migrate` (file `.sql` versioned). | ✅ |
| D-09 | HTTP router | stdlib `net/http` ServeMux (Go 1.22+). | ✅ |
| D-10 | Lifecycle status | `ASSIGNED` & `IN_PROGRESS` dipisah; teknisi menutup sendiri (`COMPLETED`) dengan foto After wajib; admin bisa reopen. | ✅ |
| D-11 | Onboarding teknisi | Admin buat teknisi → kode sekali pakai → `/start KODE` di DM bot → pilih spesialisasi. | ✅ |
| D-12 | Konfigurasi chat/grup Telegram | Tabel `telegram_groups` (purpose `TECHNICIAN_GROUP`/`ADMIN_ALERT`/`ESCALATION`) dikelola admin; nilai awal opsional dari env lewat `cmd/seed`. Tidak ada Chat ID di kode. | ✅ |
| D-13 | "Lihat Detail" | Callback → DM detail ke teknisi; tautan web bila `PUBLIC_BASE_URL` diset. | ✅ |
| D-14 | Lokasi tanpa GPS | Catatan lokasi manual wajib bila GPS tidak ada. | ✅ |
| D-15 | Aturan foto Before | 1–3 foto, ≤ 5 MB/foto, JPEG/PNG/WebP (configurable). | ✅ |
| D-16 | Notifikasi pelapor | MVP: **in-app saja**. Keterbatasan terhadap proposal (notifikasi Telegram/WhatsApp belum diimplementasikan) tetap didokumentasikan (gap §2). | ✅✏️ |
| D-17 | SLA | Durasi via env per prioritas; batas atas rentang (P4 = 2 hari, P1–2 = 5 hari); dihitung dari `created_at`; **waktu kalender 24/7**; dapat dipersingkat untuk demo. | ✅✏️ |
| D-18 | Target eskalasi | P5 yang belum diambil 15 menit → chat purpose `ESCALATION` (Kepala Unit Sarpras); fallback ke chat `ADMIN_ALERT` (grup admin fasilitas). Chat ID = konfigurasi. | ✅✏️ |
| D-19 | Penentu kategori | AI menentukan; admin dapat mengoreksi. Pelapor tidak memilih kategori. | ✅ |
| D-20 | Styling frontend | Tailwind CSS. | ✅ |
| D-21 | Akun admin awal | `cmd/seed` membaca `SEED_ADMIN_EMAIL`/`SEED_ADMIN_PASSWORD` dari `.env`, **idempotent**, password di-hash, dan menjalankan ulang tidak mereset password admin yang sudah ada. | ✅✏️ |
| D-22 | SLA peninjauan manual (`NEEDS_REVIEW`) | `review_due_at = needs_review_at + SLA_MANUAL_REVIEW` (konfigurasi awal 15 menit yang dapat diubah untuk demo, **bukan klaim SLA resmi kampus**); terlewati → alert grup admin (sekali). Tanpa prioritas default. | ✅✏️ |
| D-23 | Mekanisme proxy Next.js | `rewrites()` bawaan Next.js sebagai pilihan awal, wajib diuji (upload streaming, `Cookie`/`Set-Cookie`, timeout) pada versi Next.js terpasang; fallback ke Route Handler streaming `app/api/[...path]/route.ts` bila uji gagal. | ✅✏️ |
| D-24 | Retry AI pada laporan `NEEDS_REVIEW` | Admin boleh memicu retry AI; hasil sukses hanya menjadi **saran** (prefill form), laporan tetap `NEEDS_REVIEW` sampai admin menetapkan kategori & prioritas. | ✅ |
| D-25 | Koreksi klasifikasi admin | Endpoint koreksi kategori/prioritas dengan alasan wajib; tercatat di `report_classification_changes` + `report_status_history`; mengubah kategori melepas assignment & re-dispatch; mengubah prioritas menghitung ulang due SLA. | ✅ |
