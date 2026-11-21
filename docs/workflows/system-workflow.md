# System Workflow & Status Lifecycle

> Status: **APPROVED Phase 0.**
> Mengikuti keputusan final `[D-01]` sampai `[D-25]` di `system-design.md`.

## 1. Status laporan (`reports.status`)

| Status | Arti | Masuk dari | Pelaku |
|---|---|---|---|
| `SUBMITTED` | Laporan & foto tersimpan, menunggu/dalam analisis AI | — | Pelapor |
| `NEEDS_REVIEW` | AI gagal/output tidak valid setelah batas percobaan; **kategori & prioritas tetap kosong (`NULL`)** sampai admin menetapkan secara manual | `SUBMITTED` | Sistem |
| `DISPATCHED` | Kategori & prioritas ada, dikirim ke grup teknisi; **menunggu teknisi** | `SUBMITTED`, `NEEDS_REVIEW` (review manual admin), `ASSIGNED`/`IN_PROGRESS` (reassign / koreksi kategori), `COMPLETED` (reopen) | Sistem / Admin |
| `ASSIGNED` | Diambil satu teknisi yang spesialisasinya cocok (waktu respons tercatat) | `DISPATCHED` | Teknisi |
| `IN_PROGRESS` | Teknisi mulai menangani | `ASSIGNED` | Teknisi |
| `COMPLETED` | Selesai; foto After wajib ada | `IN_PROGRESS` | Teknisi |
| `REJECTED` | Spam/tidak valid/duplikat | `SUBMITTED`, `NEEDS_REVIEW`, `DISPATCHED` | Admin |

```mermaid
stateDiagram-v2
    [*] --> SUBMITTED: pelapor kirim laporan
    SUBMITTED --> DISPATCHED: AI sukses & valid
    SUBMITTED --> NEEDS_REVIEW: AI gagal setelah batas retry (priority & category tetap NULL)
    NEEDS_REVIEW --> DISPATCHED: admin tetapkan kategori & prioritas manual (tercatat di history & audit)
    DISPATCHED --> ASSIGNED: teknisi klaim (atomik: status + spesialisasi cocok)
    ASSIGNED --> IN_PROGRESS: teknisi mulai kerjakan
    IN_PROGRESS --> COMPLETED: foto After ada + Selesai
    ASSIGNED --> DISPATCHED: admin reassign / koreksi kategori
    IN_PROGRESS --> DISPATCHED: admin reassign / koreksi kategori
    COMPLETED --> DISPATCHED: admin reopen
    SUBMITTED --> REJECTED: admin
    NEEDS_REVIEW --> REJECTED: admin
    DISPATCHED --> REJECTED: admin
    COMPLETED --> [*]
    REJECTED --> [*]
```

Transisi lain ditolak dengan `409 INVALID_TRANSITION`. Tabel transisi ini menjadi satu fungsi di package `report` dan diuji table-driven.

### Status AI (`reports.ai_status`), terpisah dari status laporan

```mermaid
stateDiagram-v2
    [*] --> PENDING: job di-enqueue
    PENDING --> PROCESSING: worker mengambil job (lease aktif)
    PROCESSING --> COMPLETED: output valid
    PROCESSING --> PENDING: gagal sementara / lease habis (reaper), retry dijadwalkan (backoff)
    PROCESSING --> FAILED: percobaan habis / error permanen
    FAILED --> PENDING: admin retry-analysis (saran/prefill pada NEEDS_REVIEW [D-24])
    PENDING --> SKIPPED: admin klasifikasi manual sebelum AI selesai
    COMPLETED --> [*]
```

Kombinasi penting:
- `SUBMITTED + PENDING/PROCESSING` → "Sedang dianalisis".
- `NEEDS_REVIEW + FAILED` → muncul di antrean review admin dengan `location_category = NULL` dan `priority_score = NULL` (laporan **tidak hilang** dan **tidak diberi prioritas 3 default**).
- Jika admin memicu retry AI pada laporan `NEEDS_REVIEW` (`[D-24]`): hasil AI yang berhasil disimpan di `ai_analyses` sebagai saran/prefill di form admin, namun status laporan **tetap `NEEDS_REVIEW`** sampai admin mengonfirmasi kategori & prioritas secara manual.

## 2. Alur end-to-end

### 2.1 Pengajuan laporan (API, sinkron)
1. Pelapor login, isi deskripsi, ambil/pilih foto Before, browser meminta izin GPS.
   - GPS diizinkan → kirim lat/lng/akurasi; catatan lokasi tetap disarankan.
   - GPS ditolak/tidak tersedia → catatan lokasi manual wajib `[D-14]`.
2. Request masuk lewat proxy Next.js (`[D-04]`, `[D-23]`) secara streaming dengan cookie sesi dan timeout 60 detik.
3. API memvalidasi input & file (magic bytes, ukuran, jumlah).
4. File ditulis ke storage dengan key acak.
5. **Satu transaksi DB:** insert `reports (SUBMITTED, ai_status PENDING)` + `report_attachments (BEFORE)` + `report_status_history` + `jobs (AI_ANALYSIS, status QUEUED)` + notifikasi in-app "laporan diterima".
   - Jika transaksi gagal → file yang terlanjur ditulis dihapus (best-effort) dan klien menerima error.
6. Respons `201` segera — pelapor tidak menunggu AI.

### 2.2 Analisis AI, retry, perlindungan klasifikasi manual, & pemulihan job macet `[D-06]`
1. Worker `ClaimNext` job (`FOR UPDATE SKIP LOCKED`), set `jobs.status = 'PROCESSING'`, `locked_by`, `lease_expires_at = now() + AI_JOB_LEASE`, `attempts = attempts + 1`.
   - **Cek relevansi awal:** jika laporan sudah bukan `SUBMITTED` dan bukan retry `NEEDS_REVIEW` (mis. admin sudah menetapkan klasifikasi manual lebih dulu atau menolak laporan), job langsung ditandai `DONE` dengan aman tanpa memanggil AI.
   - Jika masih relevan, update `reports.ai_status = 'PROCESSING'` dan insert `ai_analyses (PROCESSING)`.
2. Panggil `Analyzer` (mock di Phase 2–3, Gemini di Phase 4) dengan deskripsi + foto Before (dibaca dari shared volume `uploads_data` `[D-07]`), timeout `AI_TIMEOUT`. Nama/email pelapor tidak dikirim.
3. Validasi output (enum kategori, prioritas 1–5, teks tidak kosong & panjang dibatasi).
4. **Sukses (dengan fencing `locked_by` & perlindungan keputusan manual admin):**
   - `ApplyAIClassification` hanya boleh menerapkan hasil ke `reports` apabila `status = 'SUBMITTED'` **dan** belum diklasifikasikan secara manual (`category_source IS NULL AND priority_source IS NULL`): satu transaksi → `jobs DONE`; `ai_analyses COMPLETED`; `reports` diisi kategori, prioritas, ringkasan, alasan, `*_source = 'AI'`, `response_due_at`/`resolution_due_at` (kalender 24/7 dari `created_at`); status `DISPATCHED`, `dispatched_at`; `report_status_history`; outbox `dispatch:<report_id>` ke grup sesuai kategori; jika prioritas 5 → outbox `critical:<report_id>` ke chat eskalasi/admin.
   - Jika laporan berstatus `NEEDS_REVIEW` (hasil retry admin `[D-24]`): `jobs DONE`; `ai_analyses COMPLETED`; laporan tetap `NEEDS_REVIEW` (hasil AI hanya menjadi saran/prefill di dashboard admin).
   - Jika hasil AI datang terlambat setelah admin sudah menetapkan klasifikasi manual atau mengubah status laporan: `reports` **tidak ditimpa** dan tidak ada dispatch ulang; `jobs` ditandai `DONE` dengan aman (hasil AI boleh tercatat di `ai_analyses` untuk log saja).
5. **Gagal sementara & retry:** jika `attempts < max_attempts` (default `AI_MAX_ATTEMPTS = 3`), kembalikan job ke `QUEUED` dengan *exponential backoff* (`AI_RETRY_BASE * 2^(attempts-1)` + jitter), lepaskan lease.
6. **Gagal permanen / batas retry tercapai (`attempts >= max_attempts`):** `jobs FAILED`; hanya jika laporan masih `SUBMITTED` & belum diklasifikasikan manual → `ai_status FAILED`, status `NEEDS_REVIEW` (`location_category = NULL`, `priority_score = NULL`, `needs_review_at = now()`, `review_due_at = now() + SLA_MANUAL_REVIEW`), catat `report_status_history`, dan enqueue outbox alert `ADMIN_ALERT`.
7. **Pemulihan job terjebak di `PROCESSING`:** loop `reaper` berkala menemukan job `PROCESSING` yang `lease_expires_at < now()` (mis. karena worker crash). Jika `attempts < max_attempts` → kembalikan ke `QUEUED` dengan backoff; jika `attempts >= max_attempts` → tandai `FAILED` dan transisikan laporan ke `NEEDS_REVIEW` (hanya bila masih `SUBMITTED` & belum diklasifikasikan manual) + alert admin.

### 2.3 Review manual & koreksi klasifikasi oleh admin `[D-25]`
Admin dapat:
- **Menetapkan klasifikasi laporan `NEEDS_REVIEW`:** memilih `location_category`, `priority_score`, dan mengisi `reason` (wajib). Sistem mencatat di `report_classification_changes`, memperbarui laporan (`*_source = 'ADMIN'`), menghitung `response_due_at` & `resolution_due_at`, memindahkan status `NEEDS_REVIEW → DISPATCHED`, **mencatat transisi di `report_status_history`**, dan meng-enqueue dispatch ke grup Telegram kategori terpilih.
- **Mengoreksi kategori atau prioritas hasil AI** pada laporan yang sudah `DISPATCHED`, `ASSIGNED`, atau `IN_PROGRESS`:
  - Setiap perubahan tercatat di `report_classification_changes` (nilai lama → nilai baru, aktor, alasan) **dan** di `report_status_history`.
  - Jika **kategori berubah**: assignment aktif (jika ada) dilepas dengan alasan audit, status kembali `DISPATCHED`, pesan di grup lama diperbarui "Dipindahkan ke kategori lain", dan tugas baru dikirim ke grup kategori baru.
  - Jika **prioritas berubah**: `response_due_at` & `resolution_due_at` dihitung ulang dari `created_at`; bila naik menjadi Prioritas 5, kirim alert kritis.

### 2.4 Dispatch ke Telegram (worker)
1. Notification sender mengambil outbox `PENDING`, merender pesan (format di `api-design.md §4`, **tanpa "saran pemeriksaan awal"**).
2. `sendMessage` ke `chat_id` grup aktif dengan `specialization = location_category` (`PUBLIC_INFRASTRUCTURE` hanya ke grup infrastruktur; `CLASSROOM` hanya ke grup kelas).
3. Simpan `telegram_message_id`, status `SENT`. Kegagalan di-retry dengan backoff; kegagalan notifikasi tidak merusak status laporan.

### 2.5 Onboarding teknisi `[D-11]`
```mermaid
sequenceDiagram
    autonumber
    participant AD as Admin (Web)
    participant API as API
    participant K as Teknisi
    participant BOT as Bot (Worker)
    participant DB as PostgreSQL
    AD->>API: POST /admin/technicians (nama)
    AD->>API: POST /admin/technicians/{id}/link-code
    API-->>AD: kode sekali pakai (ditampilkan sekali)
    AD-->>K: berikan kode (di luar sistem)
    K->>BOT: DM /start KODE
    BOT->>DB: cocokkan hash kode, belum kedaluwarsa/terpakai
    BOT->>DB: simpan telegram_user_id, private_chat_id, status PENDING_SPECIALIZATION
    BOT-->>K: tombol pilih spesialisasi [PUBLIC_INFRASTRUCTURE] [CLASSROOM]
    K->>BOT: pilih
    BOT->>DB: specialization, status ACTIVE, hapus kode
    BOT-->>K: konfirmasi & info grup sesuai spesialisasi
```
Teknisi tanpa status `ACTIVE` tidak dapat mengklaim tugas.

### 2.6 Klaim & pengerjaan
1. Teknisi menekan **Ambil/Terima Tugas** di grup → callback `c:<id>` diterima poller (hanya 1 instance poller aktif via advisory lock `[D-05]`).
2. `report.Claim` (satu transaksi atomik, dipakai baik oleh Telegram maupun web):
   - Mengunci baris teknisi (`SELECT ... FROM technicians WHERE id = $1 FOR SHARE`) untuk memastikan teknisi `ACTIVE` dan mencegah *race condition* perubahan spesialisasi saat klaim berlangsung.
   - Menjalankan `UPDATE reports SET status = 'ASSIGNED', ... WHERE id = $report AND status = 'DISPATCHED' AND location_category = $tech_spec RETURNING id`.
   - Dalam transaksi yang sama, membuat baris `report_assignments` dan `report_status_history`.
   - **Teknisi `CLASSROOM` tidak bisa mengklaim laporan `PUBLIC_INFRASTRUCTURE`, begitu pula sebaliknya** (ditolak dengan `SPECIALIZATION_MISMATCH`).
   - Jika dua teknisi mengklaim bersamaan, hanya satu yang berhasil; yang lain menerima `ALREADY_CLAIMED`.
3. Berhasil → pesan grup diedit "Diambil oleh <nama> pukul ..." dan tombol klaim dihapus; DM ke teknisi berisi detail + foto Before + tombol **Mulai Kerjakan**, **Unggah Foto After**, **Selesai**; notifikasi in-app pelapor.
4. **Lihat Detail** (`d:<id>`) → bot DM detail + foto Before `[D-13]`; tidak mengubah status.
5. **Mulai Kerjakan** → `IN_PROGRESS`, `started_at`.
6. **Unggah Foto After** → bot set `pending_after_report_id`, unduh foto via `getFile`, validasi, simpan sebagai `AFTER` (`source = TELEGRAM`) ke shared volume `uploads_data` `[D-07]`.
7. **Selesai** → `report.Complete`: ditolak bila belum ada foto After; jika ada → `COMPLETED`, `completed_at`, history, notifikasi pelapor (in-app, berisi foto After) & pembaruan pesan grup.

### 2.7 SLA & eskalasi `[D-17]`, `[D-18]`, `[D-22]`

**Dasar perhitungan waktu:** semua target SLA dihitung menggunakan **waktu kalender 24/7 (hari kalender, bukan hari kerja)** karena kerusakan fasilitas kampus (termasuk listrik, lift, air) dapat terjadi dan dilaporkan kapan saja, serta proyek demo tidak memerlukan kalender hari libur/jam kerja. Semua durasi dibaca dari environment variable agar **dapat dipersingkat untuk demo** (mis. 15 menit → 30 detik, 24 jam → 2 menit).

| Prioritas | Target respons (klaim) | Target penyelesaian (batas atas rentang proposal) |
|---|---|---|
| 5 – Kritis | < 15 menit (`15m`) | Hari yang sama / 24 jam (`24h`) |
| 4 – Tinggi | < 1 jam (`1h`) | 2 hari kalender (`48h`, dari rentang 1–2 hari) |
| 3 – Menengah | < 4 jam (`4h`) | 3 hari kalender (`72h`) |
| 1–2 – Rendah | < 12 jam (`12h`) | 5 hari kalender (`120h`, dari rentang 3–5 hari) |
| `NEEDS_REVIEW` (AI gagal) | SLA peninjauan manual: `SLA_MANUAL_REVIEW` (konfigurasi awal `15m` yang dapat diubah untuk demo; **bukan klaim SLA resmi kampus**) `[D-22]` | Dihitung setelah admin menetapkan prioritas |

**Aturan eskalasi (scanner berkala):**
1. **Eskalasi Prioritas 5 (Respons > 15 menit):** laporan `DISPATCHED` dengan `priority_score = 5`, `now() > response_due_at`, dan `response_escalated_at IS NULL` → tandai `response_escalated_at` (update bersyarat, aman multi-instance) dan enqueue **Urgent Alert** ke chat `telegram_groups` ber-purpose `ESCALATION` (Kepala Unit Sarpras). **Fallback demo `[D-18]`:** bila chat `ESCALATION` belum dikonfigurasi, sistem otomatis mengirim ke chat `ADMIN_ALERT` (grup admin fasilitas). Semua Chat ID berasal dari konfigurasi database/env, **tidak pernah di-hardcode**.
2. **Respons SLA terlewati (Prioritas 1–4):** alert ke `ADMIN_ALERT` + pengingat di grup teknisi terkait.
3. **Resolution SLA terlewati (`ASSIGNED`/`IN_PROGRESS`):** alert ke `ADMIN_ALERT` + DM ke teknisi assignee.
4. **SLA peninjauan manual terlewati (`NEEDS_REVIEW`):** bila `now() > review_due_at` dan `review_escalated_at IS NULL` → tandai `review_escalated_at` dan kirim alert ke `ADMIN_ALERT` agar admin segera meninjau.

`dedupe_key` + kolom `*_escalated_at` memastikan tidak ada eskalasi ganda.

### 2.8 Notifikasi (ringkasan event) `[D-16]`

> **Catatan cakupan MVP (`[D-16]`):** Notifikasi untuk **pelapor** pada MVP hanya melalui **in-app** (daftar notifikasi & timeline status di web). Notifikasi pelapor melalui Telegram/WhatsApp yang disebutkan di proposal **belum diimplementasikan pada MVP** dan dicatat sebagai pengembangan lanjutan.

| Event | Penerima | Kanal |
|---|---|---|
| Laporan dibuat | pelapor | in-app |
| Analisis selesai / dikirim ke teknisi | pelapor (in-app), grup teknisi (Telegram) | in-app + Telegram |
| Prioritas 5 dibuat/ditetapkan | admin / eskalasi | Telegram (`ESCALATION` fallback `ADMIN_ALERT`) |
| AI gagal (`NEEDS_REVIEW`) | admin | Telegram (`ADMIN_ALERT`) + dashboard |
| SLA peninjauan manual (`NEEDS_REVIEW`) terlewati | admin | Telegram (`ADMIN_ALERT`) |
| Diterima teknisi / status berubah / selesai (dengan foto After) | pelapor | in-app |
| SLA respons P5 terlewati (>15 menit) | Kepala Unit Sarpras (fallback grup admin fasilitas) | Telegram (`ESCALATION` → `ADMIN_ALERT`) |
| SLA respons P1–4 / SLA penyelesaian terlewati | admin / grup / assignee | Telegram |

## 3. Kasus tepi

| Kasus | Penanganan |
|---|---|
| Worker mati saat job `PROCESSING` | Lease kedaluwarsa → `reaper` mengembalikan job ke `QUEUED` (dengan backoff) atau ke `FAILED` → `NEEDS_REVIEW` bila batas percobaan tercapai `[D-06]`. |
| Dua instance worker aktif bersamaan | AI, outbox, SLA, reaper aman jalan paralel (`SKIP LOCKED`); hanya 1 instance memegang advisory lock untuk Telegram Long Polling `[D-05]`. |
| Worker restart saat long polling | Melanjutkan dari `telegram_state.last_update_id + 1`; aksi idempoten. |
| Teknisi salah spesialisasi klik tombol / panggil API | Ditolak di `UPDATE` atomik (`SPECIALIZATION_MISMATCH`). |
| Admin mengubah spesialisasi teknisi bersamaan dengan klaim | Baris teknisi dikunci `FOR SHARE` selama transaksi klaim; tidak ada assignment dengan spesialisasi tak cocok. |
| Hasil AI datang terlambat setelah admin menetapkan klasifikasi manual | `ApplyAIClassification` hanya berlaku jika `status = 'SUBMITTED'` dan belum diklasifikasikan manual; job ditandai `DONE` dengan aman tanpa menimpa keputusan admin. |
| Admin mengubah kategori laporan yang sedang dikerjakan | Assignment dilepas, status kembali `DISPATCHED`, pesan grup lama diedit "dipindahkan", tugas dikirim ke grup kategori baru; perubahan tercatat di audit & status history `[D-25]`. |
| Teknisi menekan tombol pada pesan lama | Validasi status aktual → pesan informatif, tidak ada perubahan. |
| Foto After dikirim tanpa menekan "Unggah Foto After" | Bila teknisi punya tepat satu tugas `IN_PROGRESS`, tanyakan konfirmasi; jika lebih dari satu, minta memilih. |
| Gemini mengembalikan kategori/skor di luar enum | Dianggap output invalid → retry → `NEEDS_REVIEW` (tanpa prioritas default). |
