import assert from "node:assert/strict";
import test from "node:test";
import {
  buildReportFormData,
  captureCurrentLocation,
  createReportSubmitter,
} from "../src/lib/geolocation.ts";

test("1. GPS diizinkan: mengambil latitude, longitude, accuracy dan mengirimnya bersama laporan", async () => {
  const mockGeo = {
    getCurrentPosition(success) {
      success({
        coords: {
          latitude: -6.973251,
          longitude: 107.630342,
          accuracy: 12.4,
        },
      });
    },
  };

  let sentFormData = null;
  let sendCount = 0;
  const stages = [];
  const submitter = createReportSubmitter();

  const photo = new File([new Uint8Array([0xff, 0xd8, 0xff])], "rusak.jpg", {
    type: "image/jpeg",
  });

  const outcome = await submitter.submit({
    description: "Proyektor ruang kuliah TULT 0304 mati total saat kelas berlangsung",
    category: "CLASSROOM",
    locationNote: "Gedung TULT Lantai 3 Ruang 0304",
    photos: [photo],
    mode: "auto_gps",
    captureLocation: () => captureCurrentLocation({ geolocation: mockGeo }),
    sendReport: async (fd) => {
      sendCount += 1;
      sentFormData = fd;
      return { id: "rep-1", ticket_code: "ILP-2026-0001" };
    },
    onStageChange: (stage) => stages.push(stage),
  });

  assert.equal(outcome.status, "submitted");
  assert.equal(outcome.includedGps, true);
  assert.match(outcome.confirmationMessage, /koordinat GPS/i);
  assert.equal(sendCount, 1);
  assert.ok(sentFormData);
  assert.equal(sentFormData.get("latitude"), "-6.973251");
  assert.equal(sentFormData.get("longitude"), "107.630342");
  assert.equal(sentFormData.get("gps_accuracy_m"), "12.4");
  assert.equal(sentFormData.get("location_note"), "Gedung TULT Lantai 3 Ruang 0304");
  assert.equal(sentFormData.get("location_category"), "CLASSROOM");
  assert.equal(sentFormData.getAll("photos").length, 1);
  assert.deepEqual(stages, ["capturing_gps", "submitting", "idle"]);
});

test("2. GPS ditolak: menampilkan alasan PERMISSION_DENIED, tidak mengirim koordinat palsu, dan mendukung coba lagi", async () => {
  const deniedGeo = {
    getCurrentPosition(_success, error) {
      error?.({ code: 1, message: "User denied Geolocation" });
    },
  };

  let sendCount = 0;
  const submitter = createReportSubmitter();
  const sampleVideo = new File(
    [new Uint8Array([0x00, 0x00, 0x00, 0x18, 0x66, 0x74, 0x79, 0x70])],
    "ac-bocor.mp4",
    { type: "video/mp4" }
  );

  const firstAttempt = await submitter.submit({
    description: "AC ruang kuliah di GKU 204 bocor dan menetes ke lantai",
    category: "CLASSROOM",
    locationNote: "Gedung GKU Lantai 2 Ruang 204",
    photos: [],
    videos: [sampleVideo],
    mode: "auto_gps",
    captureLocation: () => captureCurrentLocation({ geolocation: deniedGeo }),
    sendReport: async () => {
      sendCount += 1;
      return { id: "rep-denied", ticket_code: "ILP-2026-0002" };
    },
  });

  assert.equal(firstAttempt.status, "gps_failed");
  assert.equal(firstAttempt.failure.reason, "PERMISSION_DENIED");
  assert.match(firstAttempt.failure.title, /Ditolak/i);
  assert.equal(sendCount, 0);
  assert.equal(submitter.isInFlight(), false);

  // Coba lagi setelah pengguna mengizinkan GPS
  const allowedGeo = {
    getCurrentPosition(success) {
      success({
        coords: { latitude: -6.974, longitude: 107.631, accuracy: 8.0 },
      });
    },
  };

  let retryFormData = null;
  const retryAttempt = await submitter.submit({
    description: "AC ruang kuliah di GKU 204 bocor dan menetes ke lantai",
    category: "CLASSROOM",
    locationNote: "Gedung GKU Lantai 2 Ruang 204",
    photos: [],
    videos: [sampleVideo],
    mode: "auto_gps",
    captureLocation: () => captureCurrentLocation({ geolocation: allowedGeo }),
    sendReport: async (fd) => {
      sendCount += 1;
      retryFormData = fd;
      return { id: "rep-retry", ticket_code: "ILP-2026-0003" };
    },
  });

  assert.equal(retryAttempt.status, "submitted");
  assert.equal(retryAttempt.includedGps, true);
  assert.equal(sendCount, 1);
  assert.ok(retryFormData);
  assert.equal(retryFormData.get("latitude"), "-6.974000");
  assert.equal(retryFormData.get("longitude"), "107.631000");
  assert.equal(retryFormData.getAll("videos").length, 1);
});

test("3. GPS timeout, tidak tersedia, tidak didukung, atau koordinat tidak valid tidak pernah menghasilkan koordinat palsu", async () => {
  const timeoutRes = await captureCurrentLocation({
    geolocation: {
      getCurrentPosition(_s, err) {
        err?.({ code: 3, message: "Timeout expired" });
      },
    },
  });
  assert.equal(timeoutRes.ok, false);
  assert.equal(timeoutRes.reason, "TIMEOUT");

  const unavailableRes = await captureCurrentLocation({
    geolocation: {
      getCurrentPosition(_s, err) {
        err?.({ code: 2, message: "Position unavailable" });
      },
    },
  });
  assert.equal(unavailableRes.ok, false);
  assert.equal(unavailableRes.reason, "POSITION_UNAVAILABLE");

  const unsupportedRes = await captureCurrentLocation({ geolocation: null });
  assert.equal(unsupportedRes.ok, false);
  assert.equal(unsupportedRes.reason, "UNSUPPORTED");

  const invalidCoordsRes = await captureCurrentLocation({
    geolocation: {
      getCurrentPosition(success) {
        success({ coords: { latitude: Number.NaN, longitude: 999, accuracy: -5 } });
      },
    },
  });
  assert.equal(invalidCoordsRes.ok, false);
  assert.equal(invalidCoordsRes.reason, "INVALID_COORDS");

  // Guard timer ketika browser tidak memicu callback sama sekali
  const hangingRes = await captureCurrentLocation({
    timeoutMs: 20,
    geolocation: {
      getCurrentPosition() {
        // sengaja tidak memanggil callback
      },
    },
  });
  assert.equal(hangingRes.ok, false);
  assert.equal(hangingRes.reason, "TIMEOUT");
});

test("4. Pengiriman manual tanpa GPS: wajib catatan lokasi, tidak mengirim lat/lng/accuracy, dan memberi konfirmasi eksplisit", async () => {
  const submitter = createReportSubmitter();
  let sendCount = 0;
  const samplePhoto = new File([new Uint8Array([0xff, 0xd8, 0xff])], "lampu.jpg", {
    type: "image/jpeg",
  });

  // Catatan lokasi kosong -> ditolak secara ramah di client
  const emptyNoteOutcome = await submitter.submit({
    description: "Lampu penerangan koridor depan masjid kampus padam total",
    category: "PUBLIC_INFRASTRUCTURE",
    locationNote: "   ",
    photos: [samplePhoto],
    mode: "manual_without_gps",
    sendReport: async () => {
      sendCount += 1;
      return { id: "should-not-send", ticket_code: "NONE" };
    },
  });
  assert.equal(emptyNoteOutcome.status, "validation_error");
  assert.equal(emptyNoteOutcome.field, "location_note");
  assert.equal(sendCount, 0);

  // Catatan lokasi terisi -> terkirim bersih tanpa koordinat GPS
  let sentFormData = null;
  const manualOutcome = await submitter.submit({
    description: "Lampu penerangan koridor depan masjid kampus padam total",
    category: "PUBLIC_INFRASTRUCTURE",
    locationNote: "Koridor depan Masjid Syamsul Ulum",
    photos: [samplePhoto],
    mode: "manual_without_gps",
    sendReport: async (fd) => {
      sendCount += 1;
      sentFormData = fd;
      return { id: "rep-manual", ticket_code: "ILP-2026-0004" };
    },
  });

  assert.equal(manualOutcome.status, "submitted");
  assert.equal(manualOutcome.includedGps, false);
  assert.match(manualOutcome.confirmationMessage, /tanpa koordinat GPS/i);
  assert.equal(sendCount, 1);
  assert.ok(sentFormData);
  assert.equal(sentFormData.has("latitude"), false);
  assert.equal(sentFormData.has("longitude"), false);
  assert.equal(sentFormData.has("gps_accuracy_m"), false);
  assert.equal(sentFormData.get("location_note"), "Koridor depan Masjid Syamsul Ulum");
});

test("5. Anti-duplikasi: klik ganda saat pengambilan GPS masih berjalan tidak mengirim laporan dua kali", async () => {
  const submitter = createReportSubmitter();
  let gpsCalls = 0;
  let sendCalls = 0;

  const slowGeo = {
    getCurrentPosition(success) {
      gpsCalls += 1;
      setTimeout(() => {
        success({ coords: { latitude: -6.9731, longitude: 107.6302, accuracy: 10 } });
      }, 40);
    },
  };

  const samplePhoto = new File([new Uint8Array([0xff, 0xd8, 0xff])], "pintu.jpg", {
    type: "image/jpeg",
  });

  const run = () =>
    submitter.submit({
      description: "Pintu toilet pria lantai 2 gedung cacuk rusak engselnya",
      category: "PUBLIC_INFRASTRUCTURE",
      locationNote: "Gedung Cacuk Lantai 2",
      photos: [samplePhoto],
      mode: "auto_gps",
      captureLocation: () => captureCurrentLocation({ geolocation: slowGeo }),
      sendReport: async () => {
        sendCalls += 1;
        return { id: "rep-once", ticket_code: "ILP-2026-0005" };
      },
    });

  const [r1, r2, r3] = await Promise.all([run(), run(), run()]);

  assert.equal(r1.status, "submitted");
  assert.equal(r2.status, "ignored_duplicate");
  assert.equal(r3.status, "ignored_duplicate");
  assert.equal(gpsCalls, 1);
  assert.equal(sendCalls, 1);
});

test("6. buildReportFormData menolak koordinat tidak valid agar tidak pernah mengirim koordinat palsu", () => {
  const fd = buildReportFormData({
    description: "Keran air wastafel bocor deras",
    category: "PUBLIC_INFRASTRUCTURE",
    locationNote: "Toilet Gedung FIT",
    coords: { latitude: Number.NaN, longitude: 0, accuracyM: 10 },
    photos: [],
  });

  assert.equal(fd.has("latitude"), false);
  assert.equal(fd.has("longitude"), false);
  assert.equal(fd.has("gps_accuracy_m"), false);
});

test("7. Bukti wajib minimal satu (foto saja, video saja, atau foto+video) dan menolak >5 file atau format tidak didukung", async () => {
  const submitter = createReportSubmitter();
  let gpsTriggered = 0;

  // Tanpa foto dan tanpa video -> ditolak sebelum meminta izin GPS
  const noEvidence = await submitter.submit({
    description: "Kaca jendela ruang kelas 201 retak cukup panjang",
    category: "CLASSROOM",
    locationNote: "Gedung KU1 Ruang 201",
    photos: [],
    videos: [],
    mode: "auto_gps",
    captureLocation: async () => {
      gpsTriggered += 1;
      return { ok: true, coords: { latitude: -6.97, longitude: 107.63, accuracyM: 5 } };
    },
    sendReport: async () => ({ id: "never", ticket_code: "NONE" }),
  });
  assert.equal(noEvidence.status, "validation_error");
  assert.equal(noEvidence.field, "evidence");
  assert.equal(gpsTriggered, 0);

  // Format video tidak didukung (.mov) -> ditolak
  const badVideo = new File([new Uint8Array([1, 2, 3])], "clip.mov", {
    type: "video/quicktime",
  });
  const badFormat = await submitter.submit({
    description: "Kaca jendela ruang kelas 201 retak cukup panjang",
    category: "CLASSROOM",
    locationNote: "Gedung KU1 Ruang 201",
    photos: [],
    videos: [badVideo],
    mode: "manual_without_gps",
    sendReport: async () => ({ id: "never", ticket_code: "NONE" }),
  });
  assert.equal(badFormat.status, "validation_error");
  assert.equal(badFormat.field, "evidence");

  // Lebih dari 5 bukti gabungan -> ditolak
  const validImg = (i) =>
    new File([new Uint8Array([0xff, 0xd8, 0xff])], `p${i}.jpg`, { type: "image/jpeg" });
  const validVid = (i) =>
    new File([new Uint8Array([0x1a, 0x45, 0xdf, 0xa3])], `v${i}.webm`, { type: "video/webm" });

  const tooMany = await submitter.submit({
    description: "Kaca jendela ruang kelas 201 retak cukup panjang",
    category: "CLASSROOM",
    locationNote: "Gedung KU1 Ruang 201",
    photos: [validImg(1), validImg(2), validImg(3), validImg(4)],
    videos: [validVid(1), validVid(2)],
    mode: "manual_without_gps",
    sendReport: async () => ({ id: "never", ticket_code: "NONE" }),
  });
  assert.equal(tooMany.status, "validation_error");
  assert.equal(tooMany.field, "evidence");

  // Foto + Video sekaligus (total <= 5) -> berhasil dikirim di field photos dan videos
  let capturedFd = null;
  const bothOutcome = await submitter.submit({
    description: "Kaca jendela ruang kelas 201 retak cukup panjang",
    category: "CLASSROOM",
    locationNote: "Gedung KU1 Ruang 201",
    photos: [validImg(1), validImg(2)],
    videos: [validVid(1)],
    mode: "manual_without_gps",
    sendReport: async (fd) => {
      capturedFd = fd;
      return { id: "rep-both", ticket_code: "ILP-2026-0099" };
    },
  });
  assert.equal(bothOutcome.status, "submitted");
  assert.equal(capturedFd.getAll("photos").length, 2);
  assert.equal(capturedFd.getAll("videos").length, 1);
});
