# iLapor Tel-U - Sistem Pelaporan Kerusakan Fasilitas Kampus

**iLapor Tel-U** adalah aplikasi web dan bot Telegram untuk pelaporan kerusakan fasilitas kampus (Telkom University) yang dilengkapi analisis foto otomatis menggunakan **Google Gemini Vision AI**, penugasan teknisi berbasis **Telegram Bot**, serta pemantauan **SLA 24/7** secara otomatis.

- **Bot Telegram Teknisi:** [https://t.me/ilapor_tel_u_bot](https://t.me/ilapor_tel_u_bot) (`@ilapor_tel_u_bot`)
- **Arsitektur:** Modular Monolith (Next.js + Go API + Go Background Worker + PostgreSQL + Docker Compose)

---

## Tampilan Antarmuka Website

### Halaman Utama (Desktop & Mobile)
| Tampilan Desktop | Tampilan Mobile |
| :---: | :---: |
| ![Beranda Desktop](docs/screenshots/beranda-desktop.png) | <img src="docs/screenshots/beranda-mobile.png" alt="Beranda Mobile" width="240" /> |

### Halaman Login & Dashboard Admin
| Halaman Login | Dashboard Admin & Monitoring SLA 24/7 |
| :---: | :---: |
| ![Halaman Login](docs/screenshots/halaman-login.png) | ![Dashboard Admin](docs/screenshots/dashboard-admin.png) |

### Manajemen Teknisi & Integrasi Grup Telegram
![Manajemen Teknisi](docs/screenshots/manajemen-teknisi.png)

---

## Pembagian Peran & Fitur Utama

| Peran | Platform | Fitur Utama |
|---|---|---|
| **Pelapor** (Mahasiswa, Dosen, Staf) | Website (`/reporter`) | Unggah laporan (foto JPEG/PNG/WebP maks. 5 MB & video MP4/WebM maks. 25 MB, GPS otomatis / catatan lokasi), pantau riwayat status, notifikasi in-app, serta tombol **CS Gangguan** WhatsApp. |
| **Admin Sarpras** | Website (`/admin`) | Tinjau laporan masuk & antrean `NEEDS_REVIEW`, koreksi kategori/prioritas dengan jejak audit, pantau kepatuhan SLA 24/7 & filter **SLA Terlewat**, kelola teknisi + kode aktivasi sekali pakai, dan daftarkan grup Telegram. |
| **Teknisi** (`CLASSROOM` / `PUBLIC_INFRASTRUCTURE`) | Telegram Bot ([`@ilapor_tel_u_bot`](https://t.me/ilapor_tel_u_bot)) | Aktivasi via DM `/start KODE` (otomatis mendapat link grup sesuai spesialisasi), terima tiket di grup, klaim tugas secara atomik, update progres, dan wajib kirim foto **After** sebelum menyelesaikan tugas. |

---

## Alur Kerja Sistem

1. **Pelaporan (`SUBMITTED`):** Pelapor mengirim deskripsi, lokasi/GPS, dan bukti foto/video di web. Go API menyimpan laporan beserta job `AI_ANALYSIS` di PostgreSQL lalu langsung membalas cepat (`201 Created`).
2. **Analisis AI Asinkron (`AI_ANALYSIS`):** Go Worker memproses deskripsi + foto melalui **Google Gemini Vision API** (tanpa data pribadi pelapor) untuk menentukan kategori (`CLASSROOM` / `PUBLIC_INFRASTRUCTURE`), prioritas (`P1` sampai `P5`), dan ringkasan kerusakan.
   - *Fallback aman:* Jika AI gagal atau bukti ambigu (`needs_review: true`), laporan masuk status `NEEDS_REVIEW` untuk penetapan manual Admin (tidak pernah memakai prioritas default).
3. **Distribusi ke Grup Teknisi (`DISPATCHED`):** Outbox mengirim tiket lengkap dengan foto **Before** dan tombol aksi ke grup Telegram teknisi sesuai spesialisasi.
4. **Penanganan Teknisi (`ASSIGNED` -> `IN_PROGRESS` -> `COMPLETED`):** Teknisi mengklaim tugas di Telegram (anti klaim ganda), mengerjakan perbaikan, lalu wajib mengirim foto **After** melalui DM bot sebelum menandai selesai.
5. **Pemantauan SLA 24/7:** Worker SLA Scanner memindai setiap 30 detik dan mengirim eskalasi otomatis ke grup Telegram Admin/Eskalasi jika target respons atau penyelesaian terlewati.

---

## Target SLA Kalender 24/7

| Tingkat Prioritas / Kondisi | Target Respons | Target Penyelesaian |
|---|---:|---:|
| **P5 - Kritis** (Bahaya keselamatan / stop operasional) | 15 menit | 24 jam |
| **P4 - Tinggi** (Mengganggu fungsi utama ruangan) | 1 jam | 48 jam |
| **P3 - Sedang** (Masih ada alternatif) | 4 jam | 72 jam |
| **P1 & P2 - Rendah / Kosmetik** | 12 jam | 120 jam |
| **Tinjauan Manual (`NEEDS_REVIEW`)** | 15 menit | Ditetapkan Admin |

---

## Teknologi yang Digunakan

| Lapisan | Teknologi |
|---|---|
| **Frontend** | Next.js 15 (App Router), React 19, TypeScript, Tailwind CSS |
| **Backend API & Worker** | Go 1.27 (`net/http`, `pgx/v5`), arsitektur Modular Monolith |
| **Database & Queue** | PostgreSQL 16 (`FOR UPDATE SKIP LOCKED` Job Queue, Notification Outbox, Advisory Lock) |
| **AI Vision** | Google Gemini API (`google.golang.org/genai`) + `MockAnalyzer` untuk uji offline |
| **Integrasi Teknisi** | Telegram Bot API (Singleton Long Polling via PostgreSQL Advisory Lock) |
| **Infrastruktur & Storage** | Docker Compose (4 container terisolasi + shared persistent volume `/data/uploads`) |

---

## Struktur Proyek

```text
.
├── backend/                # Go Modular Monolith (cmd/api, cmd/worker, cmd/migrate, cmd/seed, internal/*, migrations/)
├── frontend/               # Next.js + TypeScript (src/app/{page,login,register,reporter,admin}, public/images/)
├── docs/                   # Dokumentasi arsitektur, skema DB, kontrak API, workflow & screenshots UI
├── docker-compose.yml      # Orkestrasi postgres, api, worker, dan frontend (demo lokal penuh)
├── netlify.toml            # Konfigurasi deployment pratinjau frontend-only di Netlify Free
└── .env.example            # Template konfigurasi environment (tanpa nilai rahasia)
```

---

## Cara Menjalankan Aplikasi

**Prasyarat:** Docker Engine 24+ dan Docker Compose v2.

```bash
# 1. Salin konfigurasi environment lokal lalu isi GEMINI_API_KEY & TELEGRAM_BOT_TOKEN (opsional untuk mode mock)
cp .env.example .env

# 2. Jalankan seluruh layanan (PostgreSQL, Go API, Go Worker, dan Frontend Next.js)
docker compose up -d --build

# 3. Jalankan migrasi database & seeder akun Admin awal
docker compose exec api /app/migrate up
docker compose exec api /app/seed

# 4. Cek kesehatan layanan
curl http://localhost:3000/api/v1/readyz
```

Setelah berjalan, buka aplikasi di `http://localhost:3000` dan hubungkan teknisi melalui bot Telegram [`@ilapor_tel_u_bot`](https://t.me/ilapor_tel_u_bot).

### Pratinjau Frontend Publik (Netlify Free)

Untuk kebutuhan peninjauan antarmuka web secara publik tanpa menyalakan backend lokal, repositori ini menyediakan konfigurasi deployment **frontend-only** melalui [`netlify.toml`](netlify.toml):

1. Hubungkan repositori GitHub ke Netlify (**Add new site -> Import an existing project**). Netlify otomatis membaca `base = "frontend"`, `command = "npm run build"`, dan `publish = "out"` (static export Next.js tanpa server runtime).
2. Tambahkan environment variable publik berikut di Netlify Site Configuration:
   - `NEXT_PUBLIC_DEMO_MODE=true`
3. Deploy situs. Pada mode pratinjau ini:
   - Halaman Beranda (`/`), Pelapor (`/reporter`), dan Dashboard Admin (`/admin`) dapat dibuka langsung dengan **data contoh simulasi** yang terisolasi di memori browser (tanpa panggilan ke backend/PostgreSQL).
   - Perubahan, penambahan teknisi, kode aktivasi, atau konfigurasi grup Telegram hanya simulasi visual sementara dan diberi label jelas pada antarmuka.
   - Jangan pernah menambahkan secret backend (`GEMINI_API_KEY`, `TELEGRAM_BOT_TOKEN`, `DATABASE_URL`, `SESSION_SECRET`) ke Netlify atau variabel `NEXT_PUBLIC_*`.

Untuk demo sistem lengkap (login asli, PostgreSQL, Gemini Vision AI, Bot Telegram, dan SLA 24/7), tetap jalankan `docker compose up -d --build` secara lokal (serta `ngrok` jika diperlukan akses publik ke backend lokal).

### Menjalankan Pengujian

```bash
# Unit test & race detector backend (offline, tanpa kuota Gemini/Telegram)
go -C backend test -race ./...

# Pengecekan TypeScript & unit test frontend
npm --prefix frontend run lint
node --test frontend/tests/*.test.mjs
```

---

## Dokumentasi Lengkap

Detail desain arsitektur, kontrak API, skema database, dan alur kerja tersedia di folder [`docs/`](docs/):
- [Arsitektur Sistem](docs/architecture/system-design.md)
- [Desain Backend](docs/architecture/backend-design.md)
- [Skema Database](docs/database/schema-design.md)
- [Kontrak API](docs/api/api-design.md)
- [Alur Kerja Sistem](docs/workflows/system-workflow.md)
- [Roadmap Pengembangan](docs/development-roadmap.md)
