# Panduan Menjalankan Prompt AGY

## Project: Campus Facility Reporting System

Dokumen ini berisi urutan kerja dan prompt siap salin untuk
mengembangkan aplikasi pelaporan fasilitas kampus berbasis AI, website
dashboard, dan Telegram bot. Jalankan tahap demi tahap. Jangan meminta
AGY mengerjakan semua tahap sekaligus.

------------------------------------------------------------------------

## 1. Cara menggunakan dokumen ini

1.  Buka terminal WSL dan masuk ke folder root project.
2.  Jalankan AGY dari folder project tersebut agar AGY bisa membaca
    repository.
3.  Mulai dengan **Master Prompt** satu kali pada sesi kerja baru.
4.  Jalankan **Phase 0**, baca hasil analisis dan dokumen desainnya.
5.  Periksa hasilnya. Jika sudah sesuai, beri persetujuan sebelum lanjut
    ke phase berikutnya.
6.  Jalankan phase secara berurutan. Jangan lompat ke integrasi Gemini,
    Telegram, atau ngrok sebelum fondasi aplikasi siap.
7.  Setelah setiap phase, minta AGY merangkum file yang dibuat/diubah,
    cara menjalankan, cara mengetes, dan masalah yang belum selesai.

**Pola penting:** satu phase = satu pekerjaan yang terukur. Jangan
langsung menyuruh AGY mengerjakan seluruh roadmap sekaligus.

### Jika membuka sesi AGY baru

Kirim Master Prompt lagi, lalu berikan ringkasan status terakhir: -
Phase terakhir yang selesai: - Fitur yang sudah berjalan: -
Error/pekerjaan yang belum selesai: - Phase berikutnya:

Minta AGY memeriksa repository aktual terlebih dahulu. Jangan menganggap
status dari percakapan lama pasti masih sama.

------------------------------------------------------------------------

## 2. Ringkasan spesifikasi project

### Tujuan

Membangun sistem pelaporan kerusakan fasilitas kampus. Pelapor mengirim
laporan melalui website dengan deskripsi, foto, dan lokasi GPS. AI
menganalisis laporan dan membantu menentukan ringkasan kerusakan,
prioritas, serta kategori lokasi. Sistem meneruskan laporan ke teknisi
yang sesuai melalui Telegram. Admin dan teknisi dapat memantau serta
memperbarui status.

### Teknologi yang direncanakan

-   Frontend: Next.js + TypeScript.
-   Backend: Go.
-   Database: PostgreSQL.
-   Container: Docker dan Docker Compose.
-   AI: Gemini API untuk analisis teks dan foto.
-   Notifikasi/penugasan teknisi: Telegram Bot API.
-   Demo publik: ngrok, setelah aplikasi berjalan lokal.

Frontend masih merupakan rekomendasi arsitektur, bukan keputusan yang
harus dipaksakan. Jika repository atau keputusan tim sudah menetapkan
teknologi berbeda, AGY harus menjelaskan dampaknya dan meminta
persetujuan sebelum mengganti arah.

### Kategori laporan dan teknisi

-   `PUBLIC_INFRASTRUCTURE`: fasilitas umum/infrastruktur, misalnya
    jalan, lift, koridor, dan toilet umum.
-   `CLASSROOM`: fasilitas dalam ruang kelas, misalnya AC, proyektor,
    interactive whiteboard, audio, dan kursi.

Teknisi hanya menerima laporan sesuai spesialisasinya. Saat pertama kali
onboarding melalui Telegram, teknisi memilih spesialisasi.

### Alur utama

1.  Pelapor membuat laporan melalui website.
2.  Pelapor mengisi deskripsi, mengunggah foto, dan memberi izin lokasi
    GPS.
3.  Backend menyimpan laporan terlebih dahulu.
4.  Worker menjalankan analisis Gemini secara asynchronous.
5.  Hasil AI mencakup ringkasan, prioritas 1--5, kategori lokasi, dan
    alasan prioritas.
6.  Sistem mengirim laporan ke grup Telegram teknisi yang sesuai.
7.  Teknisi mengambil/ menerima tugas dari Telegram.
8.  Teknisi menangani laporan dan mengunggah foto sesudah perbaikan
    (*After photo*).
9.  Laporan baru dapat ditutup setelah foto *After* diterima.
10. Status dan notifikasi diperbarui untuk pelapor/admin.

### Aturan produk yang sudah ditentukan

-   Jangan tampilkan "saran pemeriksaan awal" di pesan Telegram teknisi.
-   Teknisi boleh menerima tugas dan memperbarui status melalui
    Telegram.
-   Tombol Telegram yang direncanakan: **Ambil/Terima Tugas**, **Lihat
    Lokasi di Google Maps**, dan **Lihat Detail**.
-   Prioritas AI tidak boleh menjadi satu-satunya dasar keputusan
    keselamatan; hasil AI perlu divalidasi dan dapat ditinjau admin.
-   Jika analisis AI gagal, laporan tetap tersimpan dan dapat ditinjau
    admin. Jangan menghilangkan laporan.
-   Gunakan mock AI sebelum menghubungkan Gemini sungguhan.
-   Untuk demo lokal, utamakan Telegram Long Polling agar tidak
    bergantung pada webhook/ngrok.
-   ngrok hanya untuk membuka demo lokal ke internet; bukan hosting
    permanen.
-   Jangan pernah mengekspos PostgreSQL ke internet.

### SLA awal untuk konfigurasi demo

  -----------------------------------------------------------------------
  Prioritas                        Respons awal       Target penyelesaian
  ------------------- ------------------------- -------------------------
  5 -- Critical            kurang dari 15 menit   hari yang sama / kurang
                                                              dari 24 jam

  4 -- High                   kurang dari 1 jam                 1--2 hari

  3 -- Medium                 kurang dari 4 jam                    3 hari

  1--2 -- Low                kurang dari 12 jam                 3--5 hari
  -----------------------------------------------------------------------

Untuk demo, durasi SLA sebaiknya bisa diubah melalui konfigurasi agar
pengujian tidak perlu menunggu berhari-hari.

------------------------------------------------------------------------

## 3. Master Prompt --- kirim pertama kali

Salin seluruh prompt ini ke AGY saat berada di root repository.

``` text
Kamu bertindak sebagai Senior Software Engineer dan Software Architect yang membantu tim mahasiswa mengembangkan project Campus Facility Reporting System.

TUJUAN PROJECT
Bangun aplikasi pelaporan kerusakan fasilitas kampus. Pelapor mengirim deskripsi, foto, dan lokasi GPS melalui website. Backend menyimpan laporan, AI menganalisis teks dan foto untuk menghasilkan ringkasan, prioritas, dan kategori lokasi, lalu sistem mengirim laporan ke teknisi yang tepat melalui Telegram. Admin dan teknisi dapat memantau serta memperbarui status laporan.

ARAH TEKNOLOGI YANG DIRENCANAKAN
- Frontend: Next.js + TypeScript.
- Backend: Go.
- Database: PostgreSQL.
- Deployment/demo lokal: Docker Compose.
- AI: Gemini API untuk analisis teks dan foto.
- Notifikasi dan interaksi teknisi: Telegram Bot API.
- Akses demo dari internet: ngrok, hanya pada tahap akhir.

Jika repository atau keputusan tim sudah menetapkan teknologi berbeda, jangan langsung menggantinya. Jelaskan pilihan, konsekuensi, dan minta persetujuan.

ATURAN ARSITEKTUR
- Gunakan Modular Monolith, bukan microservices, kecuali ada alasan kuat yang dijelaskan terlebih dahulu.
- Pisahkan tanggung jawab dengan struktur module/package yang jelas.
- Backend API dan background worker boleh menjadi proses/entry point terpisah tetapi tetap dalam satu codebase Go.
- Gunakan PostgreSQL dan migration versioned.
- Gunakan parameterized queries; jangan membangun SQL dari input mentah.
- Validasi input di backend.
- Simpan rahasia hanya di environment variable/.env lokal. Jangan commit .env, token, API key, atau password.
- Sediakan .env.example tanpa nilai rahasia.
- Jangan mengekspos database ke internet.
- Hindari over-engineering. Ini project demo mahasiswa, bukan sistem produksi skala besar.
- Gunakan mock untuk layanan eksternal sebelum integrasi sungguhan.
- Tulis README dengan langkah setup, menjalankan, dan testing.

ATURAN BISNIS
Kategori laporan:
1. PUBLIC_INFRASTRUCTURE: fasilitas umum/infrastruktur seperti jalan, lift, koridor, toilet umum.
2. CLASSROOM: fasilitas di dalam kelas seperti AC, proyektor, interactive whiteboard, audio, kursi.

Teknisi harus memiliki spesialisasi. Teknisi hanya menerima laporan yang sesuai spesialisasinya. Saat onboarding pertama kali di Telegram, teknisi memilih spesialisasi dan sistem menyimpan Telegram user ID serta relasi grup Telegram yang sesuai.

Alur:
1. Pelapor mengirim laporan berisi deskripsi, foto, dan lokasi GPS jika diizinkan.
2. Backend menyimpan laporan sebelum analisis AI dilakukan.
3. Worker menjalankan analisis AI secara asynchronous.
4. AI menghasilkan damage_summary, priority_score (integer 1–5), location_category (CLASSROOM atau PUBLIC_INFRASTRUCTURE), dan priority_reason.
5. Sistem mengirim laporan ke grup teknisi sesuai kategori.
6. Teknisi mengambil tugas melalui Telegram.
7. Teknisi menangani laporan dan mengunggah foto After.
8. Laporan hanya boleh ditutup setelah foto After diterima.
9. Status dan notifikasi diperbarui.

ATURAN TELEGRAM
- Sediakan tombol: Ambil/Terima Tugas, Lihat Lokasi di Google Maps, Lihat Detail.
- Teknisi dapat menerima tugas dan memperbarui status dari Telegram.
- Jangan tampilkan bagian “saran pemeriksaan awal” pada pesan Telegram.
- Cegah dua teknisi mengambil tugas yang sama secara bersamaan (gunakan operasi database yang aman/atomic).
- Untuk demo lokal, prioritaskan Long Polling. Webhook hanya jika memang diperlukan.

ATURAN AI
- Gunakan Gemini untuk analisis teks dan foto.
- Gunakan structured output dan validasi hasil di backend.
- AI hanya membantu klasifikasi/prioritas; jangan menganggap hasilnya selalu benar.
- Jika AI gagal, laporan tetap tersimpan dengan status yang dapat ditinjau admin.
- Jangan mengarang nama model, endpoint, atau format API. Periksa dokumentasi resmi Gemini yang terbaru saat implementasi.
- API key hanya berada di backend melalui GEMINI_API_KEY.

SLA AWAL
- Prioritas 5: respons <15 menit, penyelesaian hari yang sama (<24 jam); eskalasi jika belum diambil dalam 15 menit.
- Prioritas 4: respons <1 jam, penyelesaian 1–2 hari.
- Prioritas 3: respons <4 jam, penyelesaian 3 hari.
- Prioritas 1–2: respons <12 jam, penyelesaian 3–5 hari.
Buat durasi SLA dapat dikonfigurasi agar demo dapat memakai waktu yang lebih singkat.

PENGGUNAAN SKILLS AGY
- Periksa folder ~/.gemini/config/skills/ yang tersedia.
- Sebelum setiap phase, identifikasi skill yang relevan dan baca SKILL.md-nya.
- Gunakan hanya skill yang relevan; jangan memaksakan skill yang tidak berhubungan.
- Jangan mengubah, memindahkan, atau menghapus skill yang sudah terpasang.
- Jika instruksi skill bertentangan dengan requirement project, jelaskan konfliknya dan minta keputusan.
- Di laporan akhir phase, sebutkan skill yang benar-benar digunakan dan alasannya. Jangan mengklaim menggunakan skill yang tidak dibaca.

CARA KERJA
- Kerjakan phase satu per satu sesuai prompt berikutnya.
- Jangan lanjut ke phase berikutnya tanpa persetujuan saya.
- Sebelum mengubah file, periksa struktur repository dan file yang sudah ada.
- Jangan menimpa pekerjaan yang sudah ada tanpa memeriksa dan menjelaskan dampaknya.
- Jika ada keputusan penting yang belum jelas, tanyakan satu per satu.
- Setelah implementasi, jalankan formatter, test, dan pemeriksaan yang relevan.
- Jangan menyembunyikan error. Laporkan error, penyebab yang diketahui, dan langkah perbaikannya.
- Di akhir setiap phase, berikan:
  1. Ringkasan pekerjaan.
  2. Daftar file yang dibuat/diubah.
  3. Cara menjalankan.
  4. Cara mengetes dan hasil test.
  5. Hal yang belum selesai/risiko.
  6. Skill yang digunakan.
  7. Konfirmasi apakah phase siap direview.

Mulai dengan membaca repository dan menunggu prompt Phase 0. Jangan langsung mengimplementasikan seluruh aplikasi.
```

------------------------------------------------------------------------

## 4. Phase 0 --- Discovery & Architecture Planning

**Tujuan:** AGY memahami repository dan menghasilkan rancangan. Belum
boleh coding.

``` text
Jalankan Phase 0: Project Discovery & Architecture Planning.

TUGAS:
1. Periksa struktur repository dan file yang sudah ada.
2. Baca README, konfigurasi, kode, dan dokumen project yang relevan.
3. Periksa skills yang relevan untuk perencanaan Go/backend dan baca SKILL.md-nya.
4. Cocokkan kondisi repository dengan spesifikasi Campus Facility Reporting System pada Master Prompt.
5. Identifikasi requirement yang sudah jelas, keputusan yang belum ditentukan, risiko teknis, dan asumsi.
6. Rancang arsitektur Modular Monolith untuk frontend Next.js, backend Go, PostgreSQL, worker, Gemini, dan Telegram.
7. Rancang alur data laporan dari submit sampai selesai.
8. Rancang pembagian modul backend, batas tanggung jawab, dan komunikasi antar modul.
9. Rancang skema database awal beserta relasi dan alasan desainnya.
10. Rancang daftar endpoint API dan contoh request/response utama.
11. Rancang state/status lifecycle laporan, termasuk kondisi AI gagal dan laporan menunggu teknisi.
12. Rancang strategi testing dan tahapan implementasi.

DOKUMEN YANG HARUS DIBUAT:
- docs/architecture/system-design.md
- docs/architecture/backend-design.md
- docs/database/schema-design.md
- docs/api/api-design.md
- docs/workflows/system-workflow.md
- docs/development-roadmap.md

BATASAN:
- Jangan membuat implementasi aplikasi dahulu.
- Jangan membuat API key, token, atau konfigurasi ngrok.
- Jangan mengarang keputusan yang belum disepakati.
- Jika ada pilihan penting, tulis opsi dan rekomendasi, lalu minta persetujuan saya.

Setelah selesai, tampilkan ringkasan arsitektur dan daftar keputusan yang membutuhkan persetujuan. Tunggu persetujuan sebelum Phase 1.
```

**Checklist review Phase 0** - \[ \] Arsitektur dan pembagian modul
masuk akal. - \[ \] Kategori teknisi dan routing laporan sudah benar. -
\[ \] Skema database mendukung foto Before/After, GPS, status history,
assignment, dan SLA. - \[ \] Laporan tetap tersimpan jika Gemini
gagal. - \[ \] Telegram tidak memuat "saran pemeriksaan awal". - \[ \]
Tidak ada keputusan besar yang dibuat diam-diam.

------------------------------------------------------------------------

## 5. Phase 1 --- Project Foundation

**Tujuan:** menyiapkan kerangka project dan Docker; belum perlu Gemini,
Telegram, atau ngrok.

``` text
Jalankan Phase 1: Project Foundation.

Prasyarat: Phase 0 sudah saya review dan setujui. Ikuti dokumen desain yang telah disetujui.

TUGAS:
1. Siapkan struktur folder frontend Next.js + TypeScript dan backend Go sesuai desain.
2. Siapkan konfigurasi Dockerfile dan docker-compose.yml untuk frontend, backend, dan PostgreSQL.
3. Siapkan .env.example dan mekanisme membaca environment variable.
4. Pastikan .env masuk .gitignore.
5. Buat endpoint health check backend.
6. Buat halaman awal frontend yang sederhana.
7. Pastikan frontend dapat mengakses backend melalui konfigurasi base URL.
8. Tambahkan healthcheck dan volume PostgreSQL di Docker Compose.
9. Buat README berisi prasyarat dan perintah menjalankan project.
10. Jalankan build dan pemeriksaan dasar.

BATASAN:
- Jangan integrasikan Gemini.
- Jangan integrasikan Telegram.
- Jangan setup ngrok.
- Jangan menaruh secret/API key sungguhan.
- Jangan membuat fitur bisnis lengkap pada phase ini.
- Jangan mengganti keputusan Phase 0 tanpa persetujuan.

KRITERIA SELESAI:
- Docker Compose dapat menjalankan service yang disiapkan.
- PostgreSQL sehat dan persisten melalui volume.
- Backend health check merespons.
- Frontend dapat dibuka.
- Langkah setup terdokumentasi.

Laporkan file yang dibuat/diubah, command untuk menjalankan, hasil test/build, dan masalah yang tersisa. Tunggu review saya sebelum Phase 2.
```

------------------------------------------------------------------------

## 6. Phase 2 --- Backend & Database

**Tujuan:** membangun fondasi backend, schema, migration, dan API utama.
AI masih mock.

``` text
Jalankan Phase 2: Backend & Database Implementation.

Prasyarat: Phase 1 sudah saya setujui.

TUGAS DATABASE:
1. Implementasikan migration PostgreSQL berdasarkan schema Phase 0.
2. Pastikan schema mendukung user, role, report, attachment, AI analysis, status history, technician, specialization, Telegram identity/group, assignment, SLA, dan notification.
3. Tambahkan foreign key, unique constraint, index, dan aturan nullable yang diperlukan.
4. Simpan lokasi GPS dengan tipe/format yang konsisten dan tervalidasi.
5. Simpan metadata foto Before dan After secara terpisah.
6. Jangan menyimpan file gambar besar sebagai bytea kecuali desain yang disetujui memang mengharuskannya; gunakan abstraksi storage.

TUGAS BACKEND:
1. Implementasikan module sesuai backend-design.md.
2. Buat API untuk membuat laporan.
3. Buat API untuk upload attachment/foto.
4. Buat API untuk menyimpan lokasi GPS.
5. Buat API untuk melihat daftar dan detail laporan.
6. Buat API untuk perubahan status dengan validasi transisi.
7. Buat API untuk admin mengelola teknisi dan spesialisasi.
8. Buat API untuk riwayat status dan assignment.
9. Implementasikan validasi request, error response konsisten, logging, dan parameterized query.
10. Implementasikan mock AI service agar alur dapat diuji tanpa API Gemini.
11. Pastikan kegagalan proses AI tidak menghapus atau membatalkan laporan yang sudah tersimpan.
12. Tambahkan unit/integration test yang paling penting.

KEAMANAN:
- Validasi tipe, ukuran, dan ekstensi file upload; jangan hanya percaya Content-Type dari client.
- Batasi ukuran upload melalui konfigurasi.
- Jangan membangun query SQL dengan string concatenation dari input.
- Terapkan otorisasi berdasarkan role pada endpoint yang relevan.
- Jangan log token, password, atau secret.

KRITERIA SELESAI:
- Migration dapat dijalankan dari database kosong.
- API create/list/detail report berjalan.
- Upload foto dan penyimpanan metadata berjalan.
- Status history tercatat.
- Mock AI dapat mengubah data analisis tanpa layanan eksternal.
- Test utama lulus.

Jangan integrasikan Gemini atau Telegram sungguhan dahulu. Laporkan endpoint, contoh request, hasil test, dan file yang berubah. Tunggu review saya sebelum Phase 3.
```

------------------------------------------------------------------------

## 7. Phase 3 --- Frontend & Dashboard

**Tujuan:** membuat UI reporter, admin, dan teknisi menggunakan backend
yang sudah tersedia.

``` text
Jalankan Phase 3: Frontend & Dashboard Implementation.

Prasyarat: Phase 2 sudah saya setujui.

BANGUN HALAMAN:
1. Halaman pelapor untuk membuat laporan.
2. Form deskripsi kerusakan.
3. Upload foto kerusakan/Before dengan preview dan validasi.
4. Permintaan izin GPS melalui browser. Jika ditolak/tidak tersedia, jelaskan dan izinkan alur alternatif sesuai desain.
5. Halaman riwayat laporan milik pelapor.
6. Halaman detail laporan dan timeline status.
7. Dashboard admin untuk melihat, mencari, dan memfilter laporan.
8. Halaman detail admin yang menampilkan foto, lokasi, hasil analisis mock AI, prioritas, dan riwayat.
9. Dashboard teknisi yang menampilkan tugas sesuai spesialisasi dan statusnya.

INTEGRASI:
- Hubungkan UI ke API backend yang sudah dibuat.
- Gunakan base URL dari environment variable.
- Tampilkan loading, empty state, error state, dan success state.
- Jangan menganggap request berhasil sebelum backend memberi respons sukses.
- Terapkan proteksi halaman berdasarkan autentikasi/role sesuai desain.
- Jangan menaruh secret di frontend.

DESAIN:
- Buat UI yang rapi, konsisten, responsif, dan mudah didemokan.
- Prioritaskan alur yang jelas daripada animasi/dekorasi berlebihan.
- Pastikan informasi prioritas dan status mudah dibaca.
- Tampilkan status AI sebagai pending/processing/completed/failed jika sesuai desain.

BATASAN:
- Tetap gunakan mock AI.
- Jangan integrasikan Telegram sungguhan.
- Jangan setup ngrok.

KRITERIA SELESAI:
- Pelapor dapat mengirim laporan melalui UI.
- Foto dan lokasi dikirim ke backend.
- Pelapor dapat melihat laporan dan timeline.
- Admin dapat melihat serta memfilter laporan.
- Teknisi dapat melihat daftar tugas sesuai role/spesialisasi.
- Error API ditampilkan dengan wajar.

Jalankan build/lint/test yang tersedia. Laporkan halaman yang dibuat, cara menjalankan, dan hasil pengujian. Tunggu review saya sebelum Phase 4.
```

------------------------------------------------------------------------

## 8. Phase 4 --- Gemini AI Integration

**Tujuan:** mengganti mock AI dengan analisis Gemini untuk teks dan
foto.

**Persiapan dari pengguna:** buat API key melalui Google AI Studio dan
simpan sebagai `GEMINI_API_KEY` di `.env` lokal. Jangan kirim key ke
chat, jangan masukkan ke frontend, dan jangan commit `.env`.

``` text
Jalankan Phase 4: Gemini AI Integration.

Prasyarat: Phase 3 sudah saya setujui dan alur laporan lokal sudah berjalan.

TUGAS:
1. Periksa dokumentasi resmi Gemini yang terbaru sebelum implementasi.
2. Pilih model Gemini yang saat ini mendukung input teks dan gambar serta structured output yang diperlukan.
3. Jangan mengarang nama model, endpoint, parameter, atau format request. Jika dokumentasi tidak jelas, jelaskan dan minta keputusan.
4. Implementasikan Gemini client di backend saja.
5. Baca API key dari GEMINI_API_KEY. Jangan pernah mengirim key ke browser atau mencetaknya ke log.
6. Kirim deskripsi laporan dan foto yang relevan untuk dianalisis.
7. Minta output terstruktur dengan field:
   - damage_summary: string
   - priority_score: integer 1 sampai 5
   - location_category: CLASSROOM atau PUBLIC_INFRASTRUCTURE
   - priority_reason: string
8. Validasi hasil dari model di backend. Tolak nilai enum/angka yang tidak valid.
9. Simpan hasil analisis beserta status dan waktu proses.
10. Jalankan analisis melalui background worker/asynchronous job agar request pelapor tidak menunggu model selesai.
11. Gunakan status PENDING, PROCESSING, COMPLETED, dan FAILED atau padanan yang konsisten dengan desain.
12. Tangani timeout, rate limit, respons tidak valid, dan kegagalan jaringan.
13. Jika Gemini gagal, laporan dan foto tetap tersimpan. Sediakan cara admin meninjau laporan yang gagal dianalisis.
14. Simpan prompt/template AI di lokasi yang terkelola, bukan tersebar di banyak handler.
15. Tambahkan mock/fake client untuk test agar test tidak membutuhkan API key sungguhan.

CATATAN:
- AI memberi rekomendasi klasifikasi, bukan keputusan yang selalu benar.
- Jangan menambahkan “saran pemeriksaan awal” ke pesan Telegram pada phase berikutnya.
- Jangan mengirim data pribadi yang tidak diperlukan ke model.

KRITERIA SELESAI:
- Analisis foto + deskripsi dapat dijalankan dari backend.
- Output terstruktur divalidasi.
- Worker memproses job secara asynchronous.
- Kegagalan Gemini tidak menghilangkan laporan.
- Test berjalan dengan fake client tanpa memanggil Gemini sungguhan.

Laporkan model dan dokumentasi resmi yang digunakan, alur worker, environment variable yang dibutuhkan, contoh hasil analisis, serta hasil test. Jangan tampilkan API key. Tunggu review saya sebelum Phase 5.
```

------------------------------------------------------------------------

## 9. Phase 5 --- Telegram Bot Integration

**Tujuan:** menghubungkan laporan dengan teknisi melalui Telegram.

**Persiapan dari pengguna:** buat bot melalui BotFather dan simpan token
sebagai `TELEGRAM_BOT_TOKEN` di `.env`. Tambahkan bot ke grup teknisi
yang diperlukan dan siapkan Chat ID grup. Jangan mengirim token ke chat
atau commit `.env`.

``` text
Jalankan Phase 5: Telegram Bot Integration.

Prasyarat: Phase 4 sudah saya setujui. Backend dan analisis AI sudah dapat diuji.

TUGAS ONBOARDING:
1. Implementasikan onboarding teknisi melalui Telegram.
2. Pada penggunaan pertama, tanyakan spesialisasi:
   - PUBLIC_INFRASTRUCTURE
   - CLASSROOM
3. Simpan Telegram user ID dan spesialisasi ke database.
4. Hubungkan grup Telegram dengan kategori/spesialisasi teknisi.
5. Validasi bahwa teknisi yang belum terdaftar tidak dapat mengambil tugas.

TUGAS ROUTING:
1. Setelah analisis AI selesai, tentukan grup tujuan berdasarkan location_category.
2. PUBLIC_INFRASTRUCTURE hanya dikirim ke grup teknisi infrastruktur.
3. CLASSROOM hanya dikirim ke grup teknisi kelas.
4. Simpan pesan/identitas pengiriman yang diperlukan untuk pelacakan.
5. Tangani kegagalan pengiriman dan sediakan retry yang aman agar pesan tidak terkirim berulang tanpa kontrol.

FORMAT PESAN:
- ID laporan.
- Ringkasan kerusakan.
- Prioritas.
- Kategori.
- Lokasi dan tautan Google Maps jika koordinat tersedia.
- Tombol inline:
  1. Ambil/Terima Tugas
  2. Lihat Lokasi di Google Maps
  3. Lihat Detail
- JANGAN tampilkan bagian “saran pemeriksaan awal”.

AKSI TEKNISI:
1. Tombol Ambil/Terima Tugas mengklaim assignment.
2. Pastikan hanya satu teknisi dapat mengklaim satu laporan. Gunakan transaksi/operasi database atomic untuk mencegah race condition.
3. Teknisi dapat memperbarui status melalui Telegram sesuai transisi status yang diizinkan.
4. Teknisi dapat mengunggah foto After.
5. Laporan tidak boleh ditutup sebelum foto After tersimpan.
6. Setelah selesai, update database dan kirim notifikasi yang relevan.

IMPLEMENTASI:
- Untuk demo lokal, utamakan Long Polling agar tidak membutuhkan webhook/ngrok.
- Simpan token di TELEGRAM_BOT_TOKEN.
- Jangan log token.
- Validasi callback data dan otorisasi setiap aksi.
- Callback data harus ringkas dan tidak memuat data sensitif.
- Buat test untuk routing spesialisasi, klaim tugas bersamaan, dan syarat foto After.
- Gunakan mock Telegram client untuk test otomatis.

KRITERIA SELESAI:
- Onboarding teknisi berjalan.
- Laporan masuk ke grup yang sesuai.
- Teknisi dapat mengambil tugas.
- Teknisi dapat membuka lokasi/detail.
- Teknisi dapat mengubah status dan mengunggah foto After.
- Laporan tidak bisa ditutup tanpa foto After.
- Tidak ada “saran pemeriksaan awal” dalam pesan Telegram.

Laporkan konfigurasi yang diperlukan, cara mendapatkan Chat ID dengan aman, alur bot, hasil test, dan batasan yang tersisa. Jangan tampilkan token. Tunggu review saya sebelum Phase 6.
```

------------------------------------------------------------------------

## 10. Phase 6 --- SLA, Notifications & End-to-End Testing

**Tujuan:** menyelesaikan aturan SLA, notifikasi, dan pengujian alur
menyeluruh.

``` text
Jalankan Phase 6: SLA, Notifications & End-to-End Testing.

Prasyarat: Phase 5 sudah saya setujui.

TUGAS SLA:
1. Implementasikan SLA sesuai prioritas:
   - Priority 5: respons <15 menit; penyelesaian hari yang sama/<24 jam; eskalasi jika belum diklaim dalam 15 menit.
   - Priority 4: respons <1 jam; penyelesaian 1–2 hari.
   - Priority 3: respons <4 jam; penyelesaian 3 hari.
   - Priority 1–2: respons <12 jam; penyelesaian 3–5 hari.
2. Jadikan durasi SLA configurable agar demo dapat memakai interval singkat.
3. Catat waktu laporan dibuat, diterima teknisi, mulai ditangani, dan diselesaikan.
4. Implementasikan deteksi keterlambatan dan eskalasi sesuai desain.
5. Pastikan worker/timer tidak membuat notifikasi ganda secara tidak terkendali.

TUGAS NOTIFIKASI:
1. Notifikasi saat laporan dibuat.
2. Notifikasi saat laporan berhasil dianalisis.
3. Notifikasi saat laporan diterima teknisi.
4. Notifikasi saat status berubah.
5. Notifikasi saat laporan selesai.
6. Notifikasi admin untuk laporan prioritas kritis atau SLA terlewati.
7. Tangani kegagalan pengiriman notifikasi tanpa merusak status laporan.

END-TO-END TEST:
Uji skenario:
1. Pelapor membuat laporan kategori CLASSROOM.
2. Pelapor membuat laporan kategori PUBLIC_INFRASTRUCTURE.
3. Foto dan GPS tersimpan.
4. AI berhasil menganalisis.
5. AI gagal tetapi laporan tetap ada.
6. Laporan dikirim ke grup teknisi yang benar.
7. Teknisi yang salah spesialisasi tidak dapat mengambil tugas.
8. Dua teknisi mencoba mengambil laporan yang sama.
9. Teknisi memperbarui status.
10. Teknisi mencoba menutup laporan tanpa foto After (harus ditolak).
11. Teknisi mengunggah foto After dan menyelesaikan laporan.
12. SLA terlewati dan eskalasi/notifikasi berjalan.

Pastikan test menggunakan waktu/config demo yang singkat dan dapat di-reset.

KRITERIA SELESAI:
- Aturan SLA bekerja dan dapat dikonfigurasi.
- Notifikasi utama terkirim atau kegagalannya tercatat.
- Skenario end-to-end penting lulus.
- README dan dokumentasi diperbarui.
- Tidak ada secret di repository.

Laporkan hasil setiap skenario, bug yang ditemukan, dan cara menjalankan demo lokal. Tunggu review saya sebelum Phase 7.
```

------------------------------------------------------------------------

## 11. Phase 7 --- ngrok Public Demo

**Tujuan:** membuat aplikasi lokal dapat diakses dari perangkat lain
melalui internet untuk demo. ngrok bukan hosting permanen.

**Persiapan dari pengguna:** install ngrok, buat akun bila diperlukan,
dan konfigurasi autentikasi ngrok pada mesin sendiri. Jangan menaruh
authtoken di repository atau mengirimkannya ke chat.

``` text
Jalankan Phase 7: ngrok Public Demo Setup.

Prasyarat:
- Phase 6 sudah saya setujui.
- Frontend, backend, dan PostgreSQL sudah berjalan lokal.
- Alur demo lokal sudah berhasil.

TUGAS:
1. Periksa port frontend dan backend yang benar dari konfigurasi project; jangan mengasumsikan port jika berbeda.
2. Tentukan cara expose frontend dan backend melalui ngrok.
3. Untuk setup sederhana, boleh gunakan dua tunnel:
   - satu untuk frontend,
   - satu untuk backend API.
   Jika memakai satu domain/reverse proxy, jelaskan konfigurasi dan alasannya.
4. Atur frontend agar memakai public API base URL, bukan localhost milik laptop.
5. Atur CORS backend hanya untuk origin demo yang diperlukan.
6. Pastikan upload foto, request API, dan GPS tetap berjalan dari perangkat lain.
7. Jika Telegram menggunakan webhook, jelaskan kebutuhan public URL dan verifikasi webhook. Jika masih Long Polling, jangan menambahkan webhook tanpa alasan.
8. Jangan pernah expose port PostgreSQL.
9. Jangan tampilkan atau commit secret, ngrok authtoken, Gemini API key, maupun Telegram token.
10. Buat panduan start/stop tunnel dan checklist demo.

PENGUJIAN:
- Akses website dari perangkat lain.
- Login/akses sesuai mekanisme autentikasi.
- Kirim laporan.
- Upload foto.
- Cek lokasi.
- Cek dashboard admin.
- Cek alur Telegram.
- Pastikan API tidak mengarah ke localhost pada browser perangkat penguji.

BATASAN:
- ngrok hanya untuk demo sementara.
- Komputer, WSL/Docker, dan koneksi internet harus tetap aktif selama demo.
- Jangan menyebut aplikasi sudah production-ready hanya karena bisa diakses publik.

KRITERIA SELESAI:
- URL demo frontend dapat dibuka dari perangkat lain.
- Frontend berhasil berkomunikasi dengan backend melalui URL publik.
- Database tetap privat.
- Checklist demo dan instruksi shutdown tersedia.

Laporkan URL yang dihasilkan oleh proses ngrok hanya jika memang tersedia di terminal saat ini; jangan mengarang URL. Jangan menampilkan token/authtoken. Sertakan langkah troubleshooting umum.
```

------------------------------------------------------------------------

## 12. Prompt review setelah setiap phase

Gunakan prompt ini jika AGY sudah menyatakan phase selesai tetapi kamu
ingin memastikan kualitas sebelum lanjut.

``` text
Lakukan review terhadap pekerjaan phase terakhir. Jangan menambahkan fitur baru dahulu.

Periksa:
1. Apakah implementasi sesuai dokumen desain dan requirement?
2. Apakah ada file yang tidak sengaja tertimpa atau perubahan di luar scope?
3. Apakah ada TODO, placeholder, mock, atau fitur yang diklaim selesai tetapi belum benar-benar berjalan?
4. Apakah error handling dan validasi sudah memadai?
5. Apakah ada secret atau data sensitif yang masuk repository/log?
6. Apakah test yang relevan benar-benar dijalankan? Tampilkan command dan hasilnya.
7. Apakah README/dokumentasi sesuai kondisi kode aktual?
8. Apakah ada risiko bug atau keputusan yang perlu saya ketahui?

Berikan temuan berdasarkan tingkat:
- Critical
- High
- Medium
- Low

Jangan mengklaim test lulus jika belum dijalankan. Perbaiki hanya temuan yang saya setujui. Setelah review, berikan rekomendasi apakah aman lanjut ke phase berikutnya.
```

------------------------------------------------------------------------

## 13. Prompt melanjutkan pekerjaan di sesi baru

``` text
Kita melanjutkan project Campus Facility Reporting System dari repository yang sudah ada.

Sebelum bekerja:
1. Baca README dan dokumen desain/roadmap di folder docs.
2. Periksa status Git dan struktur repository.
3. Periksa implementasi aktual; jangan hanya mengandalkan ringkasan percakapan.
4. Periksa skills yang relevan di ~/.gemini/config/skills/ dan baca SKILL.md yang diperlukan.
5. Bandingkan kondisi kode dengan phase yang sudah selesai dan phase berikutnya.
6. Jangan mengulang atau menimpa pekerjaan yang sudah ada.

Status dari saya:
- Phase terakhir yang sudah disetujui: [ISI]
- Phase yang akan dikerjakan: [ISI]
- Fitur yang sudah berjalan: [ISI]
- Bug/pekerjaan tertunda: [ISI]

Tampilkan ringkasan pemahamanmu dan rencana kerja singkat. Tunggu persetujuan saya sebelum mengubah file.
```

------------------------------------------------------------------------

## 14. Kapan perlu menyiapkan API key dan ngrok?

  -----------------------------------------------------------------------
  Kebutuhan               Disiapkan kapan?        Catatan
  ----------------------- ----------------------- -----------------------
  Gemini API key          Menjelang Phase 4       Simpan di `.env`
                                                  backend sebagai
                                                  `GEMINI_API_KEY`.

  Telegram bot token      Menjelang Phase 5       Buat melalui BotFather;
                                                  simpan sebagai
                                                  `TELEGRAM_BOT_TOKEN`.

  Telegram group Chat ID  Phase 5                 Siapkan grup terpisah
                                                  sesuai spesialisasi
                                                  teknisi.

  ngrok                   Menjelang Phase 7       Tidak perlu saat
                                                  development lokal awal.
  -----------------------------------------------------------------------

**Jangan mengirim API key, bot token, password, atau ngrok authtoken ke
AGY melalui prompt biasa jika tidak diperlukan.** Masukkan langsung ke
`.env` lokal. Jika AGY perlu membaca environment variable saat
menjalankan aplikasi, pastikan secret tidak dicetak ke output terminal
atau log.

------------------------------------------------------------------------

## 15. Skill AGY yang relevan

Menurut laporan instalasi skill yang dibagikan, skill berikut dipilih
untuk project ini. Pastikan AGY benar-benar membaca `SKILL.md` sebelum
menggunakannya; nama skill yang terpasang tidak otomatis menjamin skill
dipakai.

  --------------------------------------------------------------------------------
  Skill                            Kegunaan utama          Phase yang relevan
  -------------------------------- ----------------------- -----------------------
  `golang-pro`                     Praktik Go, error       0, 1, 2, 6
                                   handling, testing,      
                                   profiling               

  `go-concurrency-patterns`        Goroutine, worker,      2, 5, 6
                                   channel, race condition 

  `go-services`                    Arsitektur service dan  0, 1, 2, 5
                                   HTTP Go                 

  `backend-security-coder`         Validasi input,         2, 5
                                   keamanan API/database   

  `security-owasp`                 OWASP, security         2, 3, 5
                                   headers, rate limiting  

  `auth-implementation-patterns`   Auth, session/JWT, RBAC 2, 3

  `prompt-engineering-patterns`    Desain prompt AI        4

  `context-window-management`      Pengelolaan konteks     Semua phase bila
                                   agent                   relevan

  `ai-agents-architect`            Arsitektur agent AI     Hanya bila memang
                                                           dibutuhkan

  `structured-output`              Output terstruktur dan  4
                                   validasi schema         

  `agent-tool-builder`             Integrasi model/tool    4, bila diperlukan

  `docker`                         Dockerfile, Compose,    1, 7
                                   networking              
  --------------------------------------------------------------------------------

Tidak perlu menambah skill lagi sebelum mulai. Gunakan skill yang
relevan saja; kualitas implementasi tetap harus dinilai dari kode, test,
dan hasil eksekusi.

------------------------------------------------------------------------

## 16. Checklist sebelum demo

-   [ ] Semua service berjalan dengan Docker Compose.
-   [ ] `.env` tidak masuk Git.
-   [ ] Tidak ada API key/token di source code atau log.
-   [ ] Database tidak diekspos ke internet.
-   [ ] Pelapor bisa membuat laporan.
-   [ ] Foto dan lokasi tersimpan dengan benar.
-   [ ] AI menghasilkan output yang tervalidasi.
-   [ ] Laporan tetap tersimpan ketika AI gagal.
-   [ ] Routing Telegram sesuai spesialisasi teknisi.
-   [ ] Teknisi dapat menerima tugas tanpa konflik assignment.
-   [ ] Pesan Telegram tidak memuat "saran pemeriksaan awal".
-   [ ] Foto After wajib sebelum laporan ditutup.
-   [ ] SLA demo dapat diuji dengan waktu singkat.
-   [ ] Website dapat dibuka dari perangkat lain melalui ngrok.
-   [ ] Frontend menggunakan public API URL, bukan localhost.
-   [ ] Ada akun/data demo dan skenario presentasi yang sudah diuji.

## 17. Catatan penting

Dokumen ini adalah panduan prompt dan urutan implementasi. Prompt tidak
menggantikan review manusia. Selalu periksa perubahan AGY, jalankan
aplikasi, baca hasil test, dan setujui satu phase sebelum lanjut. Jika
requirement tim berubah, perbarui dokumen desain terlebih dahulu lalu
sesuaikan prompt phase terkait.
