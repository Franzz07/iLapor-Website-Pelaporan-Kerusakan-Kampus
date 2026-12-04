export type ReportLocationCategory = "CLASSROOM" | "PUBLIC_INFRASTRUCTURE";

export interface GeoCoordinates {
  latitude: number;
  longitude: number;
  accuracyM?: number;
}

export type GeoFailureReason =
  | "PERMISSION_DENIED"
  | "POSITION_UNAVAILABLE"
  | "TIMEOUT"
  | "UNSUPPORTED"
  | "INVALID_COORDS";

export type GeoCaptureResult =
  | { ok: true; coords: GeoCoordinates }
  | { ok: false; reason: GeoFailureReason; title: string; message: string };

export interface GeolocationLike {
  getCurrentPosition(
    successCallback: (position: {
      coords: {
        latitude: number;
        longitude: number;
        accuracy?: number;
      };
    }) => void,
    errorCallback?: (error: { code?: number; message?: string }) => void,
    options?: PositionOptions
  ): void;
}

export interface CaptureLocationOptions {
  geolocation?: GeolocationLike | null;
  timeoutMs?: number;
  enableHighAccuracy?: boolean;
  maximumAgeMs?: number;
}

export const DEFAULT_GPS_TIMEOUT_MS = 10000;

export function isValidGeoCoordinates(
  coords: Partial<GeoCoordinates> | null | undefined
): coords is GeoCoordinates {
  if (!coords) return false;
  const { latitude, longitude } = coords;
  if (typeof latitude !== "number" || typeof longitude !== "number") return false;
  if (!Number.isFinite(latitude) || !Number.isFinite(longitude)) return false;
  if (latitude < -90 || latitude > 90) return false;
  if (longitude < -180 || longitude > 180) return false;
  return true;
}

export function mapGeolocationError(code?: number): {
  reason: GeoFailureReason;
  title: string;
  message: string;
} {
  switch (code) {
    case 1:
      return {
        reason: "PERMISSION_DENIED",
        title: "Izin Lokasi GPS Ditolak",
        message:
          "Browser menolak akses lokasi GPS. Anda dapat mengizinkan akses lokasi lalu mencoba lagi, atau tetap mengirim laporan menggunakan catatan lokasi manual tanpa koordinat GPS.",
      };
    case 3:
      return {
        reason: "TIMEOUT",
        title: "Pengambilan Lokasi GPS Timeout",
        message:
          "Waktu pengambilan lokasi GPS habis sebelum koordinat diperoleh. Silakan coba lagi, atau kirim laporan menggunakan catatan lokasi manual tanpa koordinat GPS.",
      };
    case 2:
    default:
      return {
        reason: "POSITION_UNAVAILABLE",
        title: "Lokasi GPS Tidak Tersedia",
        message:
          "Perangkat atau browser tidak dapat menemukan lokasi GPS saat ini. Pastikan layanan lokasi aktif lalu coba lagi, atau kirim laporan menggunakan catatan lokasi manual tanpa koordinat GPS.",
      };
  }
}

export function captureCurrentLocation(
  options: CaptureLocationOptions = {}
): Promise<GeoCaptureResult> {
  const timeoutMs = options.timeoutMs ?? DEFAULT_GPS_TIMEOUT_MS;
  const enableHighAccuracy = options.enableHighAccuracy ?? true;
  const maximumAgeMs = options.maximumAgeMs ?? 0;

  const geo: GeolocationLike | null =
    options.geolocation !== undefined
      ? options.geolocation
      : typeof navigator !== "undefined" && navigator.geolocation
        ? navigator.geolocation
        : null;

  if (!geo || typeof geo.getCurrentPosition !== "function") {
    return Promise.resolve({
      ok: false,
      reason: "UNSUPPORTED",
      title: "GPS Tidak Tersedia di Browser Ini",
      message:
        "Browser atau perangkat ini tidak mendukung pengambilan lokasi GPS otomatis. Anda tetap dapat mengirim laporan menggunakan catatan lokasi manual tanpa koordinat GPS.",
    });
  }

  return new Promise<GeoCaptureResult>((resolve) => {
    let settled = false;

    const finish = (result: GeoCaptureResult) => {
      if (settled) return;
      settled = true;
      clearTimeout(guardTimer);
      resolve(result);
    };

    // Guard timer memastikan promise tidak menggantung bila browser tidak memicu callback
    const guardTimer = setTimeout(() => {
      const mapped = mapGeolocationError(3);
      finish({ ok: false, ...mapped });
    }, timeoutMs + 1000);

    try {
      geo.getCurrentPosition(
        (pos) => {
          const rawLat = pos?.coords?.latitude;
          const rawLng = pos?.coords?.longitude;
          const rawAcc = pos?.coords?.accuracy;

          if (!isValidGeoCoordinates({ latitude: rawLat, longitude: rawLng })) {
            finish({
              ok: false,
              reason: "INVALID_COORDS",
              title: "Koordinat GPS Tidak Valid",
              message:
                "Koordinat lokasi yang diterima perangkat tidak valid. Silakan coba lagi atau kirim laporan menggunakan catatan lokasi manual tanpa koordinat GPS.",
            });
            return;
          }

          const coords: GeoCoordinates = {
            latitude: rawLat,
            longitude: rawLng,
          };
          if (typeof rawAcc === "number" && Number.isFinite(rawAcc) && rawAcc >= 0) {
            coords.accuracyM = rawAcc;
          }

          finish({ ok: true, coords });
        },
        (err) => {
          const mapped = mapGeolocationError(err?.code);
          finish({ ok: false, ...mapped });
        },
        {
          enableHighAccuracy,
          timeout: timeoutMs,
          maximumAge: maximumAgeMs,
        }
      );
    } catch {
      const mapped = mapGeolocationError(2);
      finish({ ok: false, ...mapped });
    }
  });
}

export const MAX_PHOTO_BYTES = 5 * 1024 * 1024;
export const MAX_VIDEO_BYTES = 25 * 1024 * 1024;
export const MAX_EVIDENCE_FILES = 5;

export const ALLOWED_PHOTO_MIMES = ["image/jpeg", "image/png", "image/webp"] as const;
export const ALLOWED_VIDEO_MIMES = ["video/mp4", "video/webm"] as const;

export function validateEvidenceFiles(
  photos: File[],
  videos: File[]
): string | null {
  const total = photos.length + videos.length;
  if (total === 0) {
    return "Lampirkan minimal satu bukti kerusakan berupa foto atau video.";
  }
  if (total > MAX_EVIDENCE_FILES) {
    return `Maksimal ${MAX_EVIDENCE_FILES} bukti gabungan (foto dan video) per laporan.`;
  }
  for (const photo of photos) {
    if (
      photo.type &&
      !(ALLOWED_PHOTO_MIMES as readonly string[]).includes(photo.type.toLowerCase())
    ) {
      return `Format foto "${photo.name}" tidak didukung. Gunakan JPEG, PNG, atau WebP.`;
    }
    if (photo.size <= 0) {
      return `File foto "${photo.name}" kosong.`;
    }
    if (photo.size > MAX_PHOTO_BYTES) {
      return `Ukuran foto "${photo.name}" melebihi batas 5 MB.`;
    }
  }
  for (const video of videos) {
    if (
      video.type &&
      !(ALLOWED_VIDEO_MIMES as readonly string[]).includes(video.type.toLowerCase())
    ) {
      return `Format video "${video.name}" tidak didukung. Gunakan MP4 atau WebM.`;
    }
    if (video.size <= 0) {
      return `File video "${video.name}" kosong.`;
    }
    if (video.size > MAX_VIDEO_BYTES) {
      return `Ukuran video "${video.name}" melebihi batas 25 MB.`;
    }
  }
  return null;
}

export interface BuildReportFormDataInput {
  description: string;
  category: ReportLocationCategory;
  locationNote?: string;
  coords?: GeoCoordinates | null;
  photos: File[];
  videos?: File[];
}

export function buildReportFormData(input: BuildReportFormDataInput): FormData {
  const fd = new FormData();
  fd.append("description", input.description.trim());
  fd.append("location_category", input.category);

  const trimmedNote = (input.locationNote || "").trim();
  if (trimmedNote) {
    fd.append("location_note", trimmedNote);
  }

  // Jangan pernah mengirim koordinat default/palsu; hanya sertakan bila benar-benar diperoleh & valid
  if (isValidGeoCoordinates(input.coords)) {
    fd.append("latitude", input.coords.latitude.toFixed(6));
    fd.append("longitude", input.coords.longitude.toFixed(6));
    if (
      typeof input.coords.accuracyM === "number" &&
      Number.isFinite(input.coords.accuracyM) &&
      input.coords.accuracyM >= 0
    ) {
      fd.append("gps_accuracy_m", input.coords.accuracyM.toFixed(1));
    }
  }

  for (const photo of input.photos) {
    fd.append("photos", photo);
  }
  for (const video of input.videos || []) {
    fd.append("videos", video);
  }

  return fd;
}

export type ReportSubmitStage = "idle" | "capturing_gps" | "submitting";

export interface SubmitReportParams<TReport extends { id: string; ticket_code: string }> {
  description: string;
  category: ReportLocationCategory;
  locationNote: string;
  photos: File[];
  videos?: File[];
  mode: "auto_gps" | "manual_without_gps";
  captureLocation?: () => Promise<GeoCaptureResult>;
  sendReport: (formData: FormData) => Promise<TReport>;
  onStageChange?: (stage: ReportSubmitStage) => void;
}

export type SubmitReportOutcome<TReport extends { id: string; ticket_code: string }> =
  | {
      status: "submitted";
      report: TReport;
      includedGps: boolean;
      confirmationMessage: string;
    }
  | {
      status: "validation_error";
      field: "description" | "location_note" | "evidence";
      message: string;
    }
  | {
      status: "gps_failed";
      failure: Extract<GeoCaptureResult, { ok: false }>;
    }
  | {
      status: "ignored_duplicate";
    };

export function createReportSubmitter() {
  let inFlight = false;

  return {
    isInFlight(): boolean {
      return inFlight;
    },

    async submit<TReport extends { id: string; ticket_code: string }>(
      params: SubmitReportParams<TReport>
    ): Promise<SubmitReportOutcome<TReport>> {
      if (inFlight) {
        return { status: "ignored_duplicate" };
      }

      const trimmedDescription = params.description.trim();
      if (trimmedDescription.length < 10) {
        return {
          status: "validation_error",
          field: "description",
          message: "Deskripsi kerusakan wajib diisi minimal 10 karakter.",
        };
      }

      const videos = params.videos || [];
      const evidenceError = validateEvidenceFiles(params.photos, videos);
      if (evidenceError) {
        return {
          status: "validation_error",
          field: "evidence",
          message: evidenceError,
        };
      }

      const trimmedLocationNote = params.locationNote.trim();
      if (params.mode === "manual_without_gps" && trimmedLocationNote.length === 0) {
        return {
          status: "validation_error",
          field: "location_note",
          message:
            "Catatan lokasi manual wajib diisi apabila laporan dikirim tanpa koordinat GPS.",
        };
      }

      inFlight = true;
      try {
        let coords: GeoCoordinates | null = null;

        if (params.mode === "auto_gps") {
          params.onStageChange?.("capturing_gps");
          const capture = params.captureLocation ?? (() => captureCurrentLocation());
          const geoResult = await capture();
          if (!geoResult.ok) {
            return {
              status: "gps_failed",
              failure: geoResult,
            };
          }
          coords = geoResult.coords;
        }

        params.onStageChange?.("submitting");
        const fd = buildReportFormData({
          description: trimmedDescription,
          category: params.category,
          locationNote: trimmedLocationNote,
          coords,
          photos: params.photos,
          videos,
        });

        const created = await params.sendReport(fd);
        const includedGps = coords !== null;
        const confirmationMessage = includedGps
          ? `Laporan ${created.ticket_code} berhasil dikirim beserta koordinat GPS dan sedang diproses.`
          : `Laporan ${created.ticket_code} berhasil dikirim tanpa koordinat GPS (menggunakan catatan lokasi manual) dan sedang diproses.`;

        return {
          status: "submitted",
          report: created,
          includedGps,
          confirmationMessage,
        };
      } finally {
        inFlight = false;
        params.onStageChange?.("idle");
      }
    },
  };
}
