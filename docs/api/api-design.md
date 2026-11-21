# API Design — REST `/api/v1`

> Status: **APPROVED Phase 0.**
> Mengikuti keputusan final `[D-03]` (session cookie), `[D-04]`/`[D-23]` (satu origin via proxy Next.js), dan `[D-25]` (audit koreksi klasifikasi).

## 1. Konvensi

- Base path: `/api/v1`. JSON UTF-8, kecuali upload (`multipart/form-data`).
- **Topologi proxy (`[D-04]`, `[D-23]`):** browser hanya memanggil origin Next.js (`/api/v1/*`); Next.js (`rewrites()` sebagai pilihan awal, fallback Route Handler streaming bila uji Phase 1–2 gagal) meneruskan request secara streaming ke backend Go internal (`http://api:8080`), meneruskan header `Cookie`, `Set-Cookie`, `Content-Type`, dan `Origin`, mendukung upload hingga ~20 MB, dengan timeout proxy 60 detik (margin 15 detik di atas timeout backend 45 detik). Backend Go dan PostgreSQL tidak terekspos ke internet.
- Autentikasi: cookie sesi `ilapor_session` (`HttpOnly`, `SameSite=Lax`, `Path=/`, host-only tanpa `Domain`, `Secure` saat HTTPS/ngrok via `COOKIE_SECURE=true`).
- Perlindungan CSRF: same-origin + `SameSite=Lax` + validasi header `Origin` terhadap `APP_PUBLIC_ORIGINS` untuk method non-GET.
- Waktu: RFC 3339 UTC (`2026-11-21T07:30:00Z`); frontend menampilkan `Asia/Jakarta`.
- ID: UUID; `ticket_code` untuk tampilan (`ILP-000123`).
- Pagination: `?page=1&page_size=20` (maks 100) → `meta: {page, page_size, total}`.
- Role: `REPORTER`, `ADMIN`, `TECHNICIAN`. Kolom "Akses" di bawah.

### Error envelope

```json
{
  "error": {
    "code": "VALIDATION_ERROR",
    "message": "Input tidak valid.",
    "details": [
      { "field": "description", "message": "minimal 10 karakter" }
    ],
    "request_id": "01JD9X..."
  }
}
```

| HTTP | `code` |
|---|---|
| 400 | `VALIDATION_ERROR`, `INVALID_FILE` |
| 401 | `UNAUTHENTICATED` |
| 403 | `FORBIDDEN`, `SPECIALIZATION_MISMATCH` |
| 404 | `NOT_FOUND` (juga dipakai bila resource milik orang lain, agar tidak bocor) |
| 409 | `INVALID_TRANSITION`, `ALREADY_CLAIMED`, `AFTER_PHOTO_REQUIRED`, `EMAIL_TAKEN` |
| 413 | `PAYLOAD_TOO_LARGE` |
| 429 | `RATE_LIMITED` |
| 500 | `INTERNAL_ERROR` (tanpa detail internal) |

## 2. Daftar endpoint

### Health
| Method | Path | Akses | Keterangan |
|---|---|---|---|
| GET | `/healthz` | publik | proses hidup |
| GET | `/readyz` | publik | DB dapat dijangkau |

### Auth `[D-02]`, `[D-03]`
| Method | Path | Akses | Keterangan |
|---|---|---|---|
| POST | `/api/v1/auth/register` | publik | registrasi pelapor (role selalu `REPORTER`) |
| POST | `/api/v1/auth/login` | publik (rate limited) | set cookie sesi |
| POST | `/api/v1/auth/logout` | login | hapus sesi |
| GET | `/api/v1/auth/me` | login | profil + role |

### Laporan (pelapor & umum)
| Method | Path | Akses | Keterangan |
|---|---|---|---|
| POST | `/api/v1/reports` | REPORTER | buat laporan + foto Before + lokasi (multipart, atomik) |
| GET | `/api/v1/reports` | REPORTER (milik sendiri), ADMIN (semua) | list + filter |
| GET | `/api/v1/reports/{id}` | pemilik, ADMIN, teknisi assignee/spesialisasi sesuai | detail |
| GET | `/api/v1/reports/{id}/history` | sama dengan detail | timeline status |
| GET | `/api/v1/reports/{id}/attachments/{attachmentId}` | sama dengan detail | stream file foto (bukan direktori statis) |
| PATCH | `/api/v1/reports/{id}/location` | pemilik, selama status `SUBMITTED`/`NEEDS_REVIEW` | perbarui/menambah GPS atau catatan lokasi |

Catatan: Phase 2 meminta API terpisah untuk upload foto dan GPS. Usulan: pembuatan laporan **satu request multipart** (laporan tidak boleh ada tanpa foto & lokasi, dan job AI di-enqueue setelah foto tersimpan). Endpoint `PATCH .../location` menutup kebutuhan "simpan lokasi GPS" terpisah; upload foto tambahan untuk Before tidak diperlukan, foto After punya endpoint sendiri di bawah.

### Teknisi (web) — memakai service yang sama dengan Telegram
| Method | Path | Akses | Keterangan |
|---|---|---|---|
| GET | `/api/v1/technician/tasks` | TECHNICIAN | `?scope=available` (DISPATCHED sesuai spesialisasi) / `mine` |
| POST | `/api/v1/technician/tasks/{id}/claim` | TECHNICIAN | klaim atomik (cek status `DISPATCHED` + spesialisasi teknisi) |
| POST | `/api/v1/technician/tasks/{id}/start` | TECHNICIAN (assignee) | `ASSIGNED → IN_PROGRESS` |
| POST | `/api/v1/technician/tasks/{id}/after-photos` | TECHNICIAN (assignee) | upload foto After (multipart) |
| POST | `/api/v1/technician/tasks/{id}/complete` | TECHNICIAN (assignee) | `IN_PROGRESS → COMPLETED`, ditolak bila belum ada foto After |

### Admin
| Method | Path | Keterangan |
|---|---|---|
| GET | `/api/v1/admin/reports` | alias list dengan filter lengkap (`status`, `ai_status`, `category`, `priority`, `q`, `from`, `to`, `sla_breached`) |
| PATCH | `/api/v1/admin/reports/{id}/classification` | penetapan manual (`NEEDS_REVIEW → DISPATCHED`) atau koreksi kategori/prioritas hasil AI (`reason` wajib); tercatat di `report_classification_changes` & `report_status_history` `[D-25]` |
| GET | `/api/v1/admin/reports/{id}/classification-changes` | riwayat audit koreksi kategori & prioritas oleh admin `[D-25]` |
| POST | `/api/v1/admin/reports/{id}/retry-analysis` | enqueue ulang job AI (pada `NEEDS_REVIEW`, hasil sukses menjadi saran/prefill `[D-24]`) |
| POST | `/api/v1/admin/reports/{id}/reject` | tandai spam/tidak valid (`REJECTED`) + alasan |
| POST | `/api/v1/admin/reports/{id}/reopen` | `COMPLETED → DISPATCHED` (lepas assignment) + alasan |
| POST | `/api/v1/admin/reports/{id}/reassign` | lepas assignment aktif → `DISPATCHED` |
| GET | `/api/v1/admin/technicians` | list teknisi |
| POST | `/api/v1/admin/technicians` | buat teknisi (+opsional akun web) |
| PATCH | `/api/v1/admin/technicians/{id}` | ubah nama/spesialisasi/aktif |
| POST | `/api/v1/admin/technicians/{id}/link-code` | buat kode tautan Telegram sekali pakai `[D-11]` (ditampilkan sekali) |
| GET | `/api/v1/admin/telegram-groups` | list grup |
| POST | `/api/v1/admin/telegram-groups` | daftarkan grup (`chat_id`, `purpose`, `specialization`) `[D-12]`, `[D-18]` |
| PATCH | `/api/v1/admin/telegram-groups/{id}` | aktif/nonaktif |
| GET | `/api/v1/admin/sla/summary` | ringkasan pemenuhan SLA (kalender 24/7; mendukung evaluasi mingguan proposal) |

### Notifikasi in-app `[D-16]`
> Catatan MVP: notifikasi pelapor hanya tersedia di dalam aplikasi melalui endpoint berikut dan timeline status. Notifikasi pelapor via Telegram/WhatsApp yang disebut di proposal **belum diimplementasikan pada MVP**.

| Method | Path | Akses |
|---|---|---|
| GET | `/api/v1/notifications` | login (milik sendiri) |
| POST | `/api/v1/notifications/{id}/read` | login |

## 3. Contoh request/response utama

### 3.1 Buat laporan

```http
POST /api/v1/reports
Content-Type: multipart/form-data; boundary=...

description=Proyektor di ruang 3.04 tidak menyala sejak pagi, lampu indikator berkedip merah.
location_note=Gedung TULT lantai 3, ruang 3.04
latitude=-6.973007
longitude=107.630310
gps_accuracy_m=18.5
photos=@before1.jpg
```

Validasi: `description` 10–2000 karakter; `latitude/longitude` berpasangan & dalam rentang; minimal salah satu dari GPS atau `location_note` (`[D-14]`); 1–3 foto, ≤ `UPLOAD_MAX_BYTES`, tipe dari *magic bytes* ∈ JPEG/PNG/WebP `[D-15]`.

```http
HTTP/1.1 201 Created
Location: /api/v1/reports/5b3c7a7e-2f0e-4c1e-9a55-0d5f1c3e8a11
```
```json
{
  "data": {
    "id": "5b3c7a7e-2f0e-4c1e-9a55-0d5f1c3e8a11",
    "ticket_code": "ILP-000123",
    "status": "SUBMITTED",
    "ai_status": "PENDING",
    "description": "Proyektor di ruang 3.04 tidak menyala sejak pagi, lampu indikator berkedip merah.",
    "location": {
      "latitude": -6.973007,
      "longitude": 107.63031,
      "accuracy_m": 18.5,
      "note": "Gedung TULT lantai 3, ruang 3.04",
      "maps_url": "https://www.google.com/maps?q=-6.973007,107.630310"
    },
    "attachments": [
      { "id": "a1f0...", "kind": "BEFORE", "mime_type": "image/jpeg", "url": "/api/v1/reports/5b3c.../attachments/a1f0..." }
    ],
    "created_at": "2026-11-21T07:30:00Z"
  }
}
```

### 3.2 Detail laporan (setelah AI)

```json
{
  "data": {
    "id": "5b3c7a7e-...",
    "ticket_code": "ILP-000123",
    "status": "DISPATCHED",
    "ai_status": "COMPLETED",
    "classification": {
      "location_category": "CLASSROOM",
      "category_source": "AI",
      "priority_score": 4,
      "priority_source": "AI",
      "damage_summary": "Proyektor kelas tidak menyala; indikator merah menandakan kemungkinan lampu/daya bermasalah.",
      "priority_reason": "Mengganggu kegiatan belajar mengajar di ruang kelas, tidak membahayakan keselamatan."
    },
    "sla": {
      "response_due_at": "2026-11-21T08:30:00Z",
      "resolution_due_at": "2026-11-23T07:30:00Z",
      "response_breached": false,
      "resolution_breached": false
    },
    "assignee": null,
    "timestamps": {
      "created_at": "2026-11-21T07:30:00Z",
      "dispatched_at": "2026-11-21T07:30:12Z",
      "assigned_at": null, "started_at": null, "completed_at": null
    }
  }
}
```

Untuk pelapor, field internal (mis. `priority_reason`) dapat disembunyikan — keputusan tampilan di Phase 3.

### 3.3 List laporan admin

```http
GET /api/v1/admin/reports?status=NEEDS_REVIEW&page=1&page_size=20
```
```json
{
  "data": [
    {
      "id": "...",
      "ticket_code": "ILP-000120",
      "status": "NEEDS_REVIEW",
      "ai_status": "FAILED",
      "location_category": null,
      "priority_score": null,
      "review_due_at": "2026-11-21T07:45:00Z",
      "review_breached": false,
      "created_at": "2026-11-21T07:30:00Z"
    }
  ],
  "meta": { "page": 1, "page_size": 20, "total": 1 }
}
```

### 3.4 Penetapan / koreksi klasifikasi (admin) `[D-25]`

```http
PATCH /api/v1/admin/reports/5b3c.../classification
Content-Type: application/json

{
  "location_category": "PUBLIC_INFRASTRUCTURE",
  "priority_score": 5,
  "reason": "Kabel terkelupas di koridor, berbahaya bagi mahasiswa."
}
```
Validasi: `location_category` dan `priority_score` wajib; `reason` wajib (3–500 karakter) untuk jejak audit.
```json
{
  "data": {
    "id": "5b3c...",
    "status": "DISPATCHED",
    "location_category": "PUBLIC_INFRASTRUCTURE",
    "category_source": "ADMIN",
    "priority_score": 5,
    "priority_source": "ADMIN",
    "sla": {
      "response_due_at": "2026-11-21T07:45:00Z",
      "resolution_due_at": "2026-11-22T07:30:00Z"
    }
  }
}
```
Perubahan otomatis dicatat di `report_classification_changes` dan `report_status_history`.

### 3.5 Klaim tugas (web)

```http
POST /api/v1/technician/tasks/5b3c.../claim
```
Sukses `200`:
```json
{ "data": { "id": "5b3c...", "status": "ASSIGNED", "assigned_at": "2026-11-21T07:41:03Z" } }
```
Sudah diambil `409`:
```json
{ "error": { "code": "ALREADY_CLAIMED", "message": "Tugas sudah diambil teknisi lain." } }
```
Spesialisasi tidak cocok `403` (mis. teknisi `CLASSROOM` mencoba mengambil laporan `PUBLIC_INFRASTRUCTURE`):
```json
{ "error": { "code": "SPECIALIZATION_MISMATCH", "message": "Tugas ini bukan untuk spesialisasi Anda." } }
```

### 3.6 Selesaikan tanpa foto After

```http
POST /api/v1/technician/tasks/5b3c.../complete
```
```json
{ "error": { "code": "AFTER_PHOTO_REQUIRED", "message": "Unggah foto After sebelum menyelesaikan laporan." } }
```

### 3.7 Kode tautan teknisi (admin)

```http
POST /api/v1/admin/technicians/9e2d.../link-code
```
```json
{ "data": { "code": "K7Q-4MZ-P2", "expires_at": "2026-11-22T07:30:00Z",
            "instruction": "Teknisi mengirim /start K7Q-4MZ-P2 ke bot Ilapor secara pribadi." } }
```
Kode hanya ditampilkan sekali; DB menyimpan hash-nya.

## 4. Kontrak Telegram (bukan HTTP, tapi antarmuka publik)

**Pesan tugas ke grup** (dispatch) — tanpa bagian "saran pemeriksaan awal":
```text
🛠️ Laporan Baru ILP-000123
Prioritas : 4 – Tinggi
Kategori  : Ruang Kelas
Ringkasan : Proyektor kelas tidak menyala; indikator merah ...
Lokasi    : Gedung TULT lantai 3, ruang 3.04
Batas respons: 15:30 WIB
```
Tombol inline:
| Tombol | Jenis | Data |
|---|---|---|
| Ambil/Terima Tugas | callback | `c:<report_uuid>` |
| Lihat Lokasi di Google Maps | URL | `https://www.google.com/maps?q=<lat>,<lng>` (disembunyikan bila tanpa GPS) |
| Lihat Detail | callback `[D-13]` | `d:<report_uuid>` |

Callback data ≤ 64 byte (batas Telegram), tanpa data pribadi. Aksi lanjutan di DM teknisi: `s:<id>` (mulai kerjakan), `a:<id>` (unggah foto After), `f:<id>` (selesai). Setiap callback divalidasi: pengirim teknisi `ACTIVE`, spesialisasi = kategori laporan, dan untuk `s/a/f` harus assignee.

Perintah bot: `/start <KODE>` (onboarding), `/tugas` (daftar tugas aktif), `/chatid` (di grup, hanya membalas chat ID untuk konfigurasi admin `[D-12]`).
