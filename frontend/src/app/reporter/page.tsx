"use client";

import React, { useCallback, useEffect, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import {
  api,
  ApiError,
  AuthUser,
  InAppNotificationItem,
  IS_DEMO_MODE,
  isBackendUnavailableError,
  LocationCategory,
  ReportItem,
  StatusHistoryEntry,
} from "@/lib/api";
import { setDemoRole } from "@/lib/demo-data";
import { BackendOfflineCard } from "@/components/demo-banner";
import {
  ALLOWED_PHOTO_MIMES,
  ALLOWED_VIDEO_MIMES,
  createReportSubmitter,
  GeoCaptureResult,
  MAX_EVIDENCE_FILES,
  MAX_PHOTO_BYTES,
  MAX_VIDEO_BYTES,
  ReportSubmitStage,
} from "@/lib/geolocation";
import { TopNavbar } from "@/components/navbar";
import { CampusHeaderSilhouette } from "@/components/campus-visuals";
import {
  AIStatusBadge,
  CategoryBadge,
  formatActorLabel,
  formatAttachmentKindLabel,
  formatFileSize,
  formatJakartaDate,
  formatStatusLabel,
  isVideoMimeType,
  PriorityBadge,
  StatusBadge,
} from "@/components/badges";

interface MediaPreview {
  file: File;
  previewUrl: string;
}

function categoryThumbnail(cat?: LocationCategory | null): string {
  return cat === "PUBLIC_INFRASTRUCTURE"
    ? "/images/category-infrastructure.webp"
    : "/images/category-classroom.webp";
}

export default function ReporterDashboardPage() {
  const router = useRouter();
  const [user, setUser] = useState<AuthUser | null>(null);
  const [authChecking, setAuthChecking] = useState(true);
  const [backendOfflineMsg, setBackendOfflineMsg] = useState<string | null>(null);

  // Mobile-first view switcher so phone users see only the form during reporting
  const [mobileSection, setMobileSection] = useState<"form" | "list">("form");

  // Reports list & pagination
  const [reports, setReports] = useState<ReportItem[]>([]);
  const [totalReports, setTotalReports] = useState(0);
  const [page, setPage] = useState(1);
  const [statusFilter, setStatusFilter] = useState<string>("");
  const [loadingReports, setLoadingReports] = useState(false);

  // Selected report detail & timeline
  const [selectedReport, setSelectedReport] = useState<ReportItem | null>(null);
  const [history, setHistory] = useState<StatusHistoryEntry[]>([]);
  const [loadingDetail, setLoadingDetail] = useState(false);

  // Form state for creating a new report
  const [categoryHint, setCategoryHint] = useState<LocationCategory>("CLASSROOM");
  const [description, setDescription] = useState("");
  const [locationNote, setLocationNote] = useState("");
  const [photos, setPhotos] = useState<MediaPreview[]>([]);
  const [videos, setVideos] = useState<MediaPreview[]>([]);
  const [submitStage, setSubmitStage] = useState<ReportSubmitStage>("idle");
  const [gpsFailure, setGpsFailure] = useState<Extract<GeoCaptureResult, { ok: false }> | null>(
    null
  );
  const submitterRef = useRef(createReportSubmitter());
  const locationNoteRef = useRef<HTMLInputElement | null>(null);
  const activeUrlsRef = useRef<Set<string>>(new Set());

  // Global notifications & messages
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [successNotice, setSuccessNotice] = useState<{
    message: string;
    withoutGps: boolean;
  } | null>(null);
  const [activeTab, setActiveTab] = useState<"reports" | "notifications">("reports");
  const [notifications, setNotifications] = useState<InAppNotificationItem[]>([]);
  const [unreadNotifCount, setUnreadNotifCount] = useState(0);
  const [loadingNotifs, setLoadingNotifs] = useState(false);
  const [markingNotifId, setMarkingNotifId] = useState<string | null>(null);

  useEffect(() => {
    if (typeof window !== "undefined") {
      const cat = new URLSearchParams(window.location.search).get("category");
      if (cat === "CLASSROOM" || cat === "PUBLIC_INFRASTRUCTURE") {
        setCategoryHint(cat);
      }
    }
  }, []);

  useEffect(() => {
    const tracked = activeUrlsRef.current;
    return () => {
      tracked.forEach((url) => URL.revokeObjectURL(url));
      tracked.clear();
    };
  }, []);

  const loadReports = useCallback(
    async (pageNum: number, statusVal: string) => {
      setLoadingReports(true);
      try {
        const res = await api.listReports({
          page: pageNum,
          page_size: 10,
          status: statusVal || undefined,
        });
        setReports(res.data || []);
        setTotalReports(res.meta?.total || 0);
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          router.replace("/login");
          return;
        }
        setErrorMsg(
          err instanceof Error ? err.message : "Gagal memuat daftar laporan. Silakan muat ulang."
        );
      } finally {
        setLoadingReports(false);
      }
    },
    [router]
  );

  const loadReportDetail = useCallback(async (reportId: string) => {
    setLoadingDetail(true);
    try {
      const [rep, hist] = await Promise.all([
        api.getReport(reportId),
        api.getReportHistory(reportId),
      ]);
      setSelectedReport(rep);
      setHistory(hist || []);
    } catch (err) {
      setErrorMsg(
        err instanceof Error ? err.message : "Gagal memuat detail laporan. Coba pilih ulang."
      );
    } finally {
      setLoadingDetail(false);
    }
  }, []);

  const loadNotifications = useCallback(async () => {
    setLoadingNotifs(true);
    try {
      const res = await api.listNotifications({ page: 1, page_size: 30 });
      setNotifications(res.data || []);
      setUnreadNotifCount(res.meta?.unread_count || 0);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        router.replace("/login");
        return;
      }
      setErrorMsg(err instanceof Error ? err.message : "Gagal memuat notifikasi.");
    } finally {
      setLoadingNotifs(false);
    }
  }, [router]);

  const handleMarkNotificationRead = useCallback(async (id: string) => {
    setMarkingNotifId(id);
    try {
      const updated = await api.markNotificationRead(id);
      setNotifications((prev) =>
        prev.map((item) => (item.id === id ? { ...item, read_at: updated.read_at } : item))
      );
      setUnreadNotifCount((prev) => Math.max(0, prev - 1));
    } catch (err) {
      setErrorMsg(
        err instanceof Error ? err.message : "Gagal menandai notifikasi telah dibaca."
      );
    } finally {
      setMarkingNotifId(null);
    }
  }, []);

  const checkSession = useCallback(async () => {
    setAuthChecking(true);
    setBackendOfflineMsg(null);
    if (IS_DEMO_MODE) {
      setDemoRole("REPORTER");
    }
    try {
      const u = await api.getMe();
      if (u.role === "ADMIN") {
        router.replace("/admin");
        return;
      }
      if (u.role !== "REPORTER") {
        await api.logout().catch(() => null);
        router.replace("/login");
        return;
      }
      setUser(u);
      setAuthChecking(false);
      void loadReports(1, "");
      void loadNotifications();
    } catch (err) {
      if (!IS_DEMO_MODE && isBackendUnavailableError(err)) {
        setBackendOfflineMsg(
          err instanceof Error
            ? err.message
            : "Server backend sedang tidak aktif. Jalankan backend lokal untuk membuka halaman Pelapor."
        );
        setAuthChecking(false);
        return;
      }
      router.replace("/login");
    }
  }, [router, loadReports, loadNotifications]);

  useEffect(() => {
    void checkSession();
  }, [checkSession]);

  const handlePhotoChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const fileList = e.target.files;
    if (!fileList) return;
    const nextFiles = Array.from(fileList);
    e.target.value = "";

    if (photos.length + videos.length + nextFiles.length > MAX_EVIDENCE_FILES) {
      setErrorMsg(`Maksimal ${MAX_EVIDENCE_FILES} file gabungan (foto dan video) per laporan.`);
      return;
    }

    for (const file of nextFiles) {
      if (
        file.type &&
        !(ALLOWED_PHOTO_MIMES as readonly string[]).includes(file.type.toLowerCase())
      ) {
        setErrorMsg(`Format foto "${file.name}" tidak didukung. Gunakan JPEG, PNG, atau WebP.`);
        return;
      }
      if (file.size <= 0) {
        setErrorMsg(`File foto "${file.name}" kosong.`);
        return;
      }
      if (file.size > MAX_PHOTO_BYTES) {
        setErrorMsg(`Ukuran foto "${file.name}" melebihi batas 5 MB.`);
        return;
      }
    }

    setErrorMsg(null);
    const added: MediaPreview[] = nextFiles.map((file) => {
      const previewUrl = URL.createObjectURL(file);
      activeUrlsRef.current.add(previewUrl);
      return { file, previewUrl };
    });
    setPhotos((prev) => [...prev, ...added]);
  };

  const handleVideoChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const fileList = e.target.files;
    if (!fileList) return;
    const nextFiles = Array.from(fileList);
    e.target.value = "";

    if (photos.length + videos.length + nextFiles.length > MAX_EVIDENCE_FILES) {
      setErrorMsg(`Maksimal ${MAX_EVIDENCE_FILES} file gabungan (foto dan video) per laporan.`);
      return;
    }

    for (const file of nextFiles) {
      if (
        file.type &&
        !(ALLOWED_VIDEO_MIMES as readonly string[]).includes(file.type.toLowerCase())
      ) {
        setErrorMsg(`Format video "${file.name}" tidak didukung. Gunakan MP4 atau WebM.`);
        return;
      }
      if (file.size <= 0) {
        setErrorMsg(`File video "${file.name}" kosong.`);
        return;
      }
      if (file.size > MAX_VIDEO_BYTES) {
        setErrorMsg(`Ukuran video "${file.name}" melebihi batas 25 MB.`);
        return;
      }
    }

    setErrorMsg(null);
    const added: MediaPreview[] = nextFiles.map((file) => {
      const previewUrl = URL.createObjectURL(file);
      activeUrlsRef.current.add(previewUrl);
      return { file, previewUrl };
    });
    setVideos((prev) => [...prev, ...added]);
  };

  const handleRemovePhoto = (idx: number) => {
    setPhotos((prev) => {
      const target = prev[idx];
      if (target) {
        URL.revokeObjectURL(target.previewUrl);
        activeUrlsRef.current.delete(target.previewUrl);
      }
      return prev.filter((_, i) => i !== idx);
    });
  };

  const handleRemoveVideo = (idx: number) => {
    setVideos((prev) => {
      const target = prev[idx];
      if (target) {
        URL.revokeObjectURL(target.previewUrl);
        activeUrlsRef.current.delete(target.previewUrl);
      }
      return prev.filter((_, i) => i !== idx);
    });
  };

  const runReportSubmission = async (mode: "auto_gps" | "manual_without_gps") => {
    if (submitterRef.current.isInFlight()) {
      return;
    }

    setErrorMsg(null);
    setSuccessNotice(null);
    if (mode === "auto_gps") {
      setGpsFailure(null);
    }

    try {
      const outcome = await submitterRef.current.submit({
        description,
        category: categoryHint,
        locationNote,
        photos: photos.map((p) => p.file),
        videos: videos.map((v) => v.file),
        mode,
        sendReport: (fd) => api.createReport(fd),
        onStageChange: setSubmitStage,
      });

      if (outcome.status === "ignored_duplicate") {
        return;
      }

      if (outcome.status === "validation_error") {
        setErrorMsg(outcome.message);
        if (outcome.field === "location_note") {
          locationNoteRef.current?.focus();
        }
        return;
      }

      if (outcome.status === "gps_failed") {
        setGpsFailure(outcome.failure);
        return;
      }

      setGpsFailure(null);
      setSuccessNotice({
        message: IS_DEMO_MODE
          ? `${outcome.confirmationMessage} (Simulasi sementara di browser - tidak tersimpan ke server, tidak dikirim ke AI/Telegram).`
          : outcome.confirmationMessage,
        withoutGps: !outcome.includedGps,
      });
      setDescription("");
      setLocationNote("");
      photos.forEach((p) => {
        URL.revokeObjectURL(p.previewUrl);
        activeUrlsRef.current.delete(p.previewUrl);
      });
      videos.forEach((v) => {
        URL.revokeObjectURL(v.previewUrl);
        activeUrlsRef.current.delete(v.previewUrl);
      });
      setPhotos([]);
      setVideos([]);

      await loadReports(1, statusFilter);
      void loadNotifications();
      await loadReportDetail(outcome.report.id);
      setActiveTab("reports");
      setMobileSection("list");
    } catch (err) {
      if (err instanceof ApiError) {
        const details =
          err.details.length > 0
            ? " (" + err.details.map((d) => `${d.field}: ${d.message}`).join(", ") + ")"
            : "";
        setErrorMsg(err.message + details);
      } else {
        setErrorMsg("Gagal mengirim laporan kerusakan. Periksa jaringan lalu coba lagi.");
      }
    }
  };

  const handleCreateReport = async (e: React.FormEvent) => {
    e.preventDefault();
    await runReportSubmission("auto_gps");
  };

  const isBusy = submitStage !== "idle";
  const totalSelectedFiles = photos.length + videos.length;

  if (backendOfflineMsg) {
    return (
      <BackendOfflineCard
        pageTitle="Halaman Pelapor"
        message={backendOfflineMsg}
        onRetry={() => void checkSession()}
      />
    );
  }

  if (authChecking || !user) {
    return (
      <main
        id="konten-utama"
        className="flex min-h-screen items-center justify-center bg-canvas p-6"
      >
        <div className="rounded-2xl border border-line bg-white px-6 py-4 text-sm font-medium text-muted shadow-sm">
          Memuat halaman Pelapor...
        </div>
      </main>
    );
  }

  return (
    <div className="min-h-screen bg-canvas text-ink">
      <TopNavbar user={user} activeRole="REPORTER" />

      <main id="konten-utama" className="mx-auto max-w-7xl px-4 pb-24 pt-5 sm:px-6 sm:pb-20 sm:pt-7">
        {/* Mobile View Switcher (keeps mobile reporting uncluttered) */}
        <div
          role="tablist"
          aria-label="Menu Pelapor"
          className="mb-5 grid grid-cols-2 gap-2 rounded-2xl border border-line bg-white p-1.5 shadow-sm lg:hidden"
        >
          <button
            type="button"
            role="tab"
            aria-selected={mobileSection === "form"}
            onClick={() => setMobileSection("form")}
            className={`min-h-[44px] rounded-xl px-3 py-2 text-xs font-extrabold transition-colors ${
              mobileSection === "form"
                ? "bg-crimson text-white"
                : "text-ink hover:bg-stonewarm"
            }`}
          >
            Buat Laporan
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={mobileSection === "list"}
            onClick={() => setMobileSection("list")}
            className={`min-h-[44px] rounded-xl px-3 py-2 text-xs font-extrabold transition-colors ${
              mobileSection === "list"
                ? "bg-crimson text-white"
                : "text-ink hover:bg-stonewarm"
            }`}
          >
            Laporan Saya ({totalReports})
          </button>
        </div>

        {errorMsg && (
          <div
            role="alert"
            className="mb-5 flex items-center justify-between gap-3 rounded-2xl border border-crimson bg-blush px-4 py-3 text-xs font-semibold text-crimson-dark"
          >
            <span>{errorMsg}</span>
            <button
              type="button"
              aria-label="Tutup pesan kesalahan"
              onClick={() => setErrorMsg(null)}
              className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg font-bold text-crimson-dark hover:bg-white/60"
            >
              ✕
            </button>
          </div>
        )}

        {successNotice && (
          <div
            role="status"
            className={`mb-5 flex items-center justify-between gap-3 rounded-2xl border px-4 py-3 text-xs font-semibold ${
              successNotice.withoutGps
                ? "border-[#D97706] bg-[#FEF3C7] text-[#78350F]"
                : "border-[#10B981] bg-[#D1FAE5] text-[#065F46]"
            }`}
          >
            <span>{successNotice.message}</span>
            <button
              type="button"
              aria-label="Tutup notifikasi berhasil"
              onClick={() => setSuccessNotice(null)}
              className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg font-bold hover:bg-black/5"
            >
              ✕
            </button>
          </div>
        )}

        <div className="grid gap-7 lg:grid-cols-12">
          {/* Left Column: Minimalist Visual Report Form (matching screen 6 of referensi web ui.jpg) */}
          <section
            className={`lg:col-span-5 ${mobileSection === "form" ? "block" : "hidden lg:block"}`}
          >
            <div className="overflow-hidden rounded-3xl border border-line bg-white shadow-sm">
              {/* Crimson Header with Campus Silhouette */}
              <div className="on-crimson flex items-center justify-between gap-3 bg-crimson px-5 py-4 text-white sm:px-6">
                <div>
                  <h1 className="text-lg font-extrabold tracking-tight text-white sm:text-xl">
                    Lapor Kerusakan
                  </h1>
                  <p className="mt-0.5 text-xs text-canvas">
                    Pilih area, isi detail singkat, dan unggah bukti.
                  </p>
                </div>
                <CampusHeaderSilhouette />
              </div>

              <form
                onSubmit={(e) => void handleCreateReport(e)}
                className="space-y-4 p-5 sm:p-6"
              >
                {/* 1. Visual Category Picker Cards */}
                <fieldset>
                  <legend className="text-xs font-extrabold text-ink">Area Fasilitas</legend>
                  <div className="mt-2 grid grid-cols-2 gap-2.5">
                    {(
                      [
                        {
                          value: "CLASSROOM" as const,
                          title: "Ruang Kelas",
                          sub: "AC, proyektor, kursi",
                          img: "/images/category-classroom.webp",
                          alt: "Ilustrasi fasilitas ruang kelas",
                        },
                        {
                          value: "PUBLIC_INFRASTRUCTURE" as const,
                          title: "Infrastruktur",
                          sub: "Toilet, lift, koridor",
                          img: "/images/category-infrastructure.webp",
                          alt: "Ilustrasi infrastruktur umum kampus",
                        },
                      ] as const
                    ).map((opt) => {
                      const active = categoryHint === opt.value;
                      return (
                        <button
                          key={opt.value}
                          type="button"
                          aria-pressed={active}
                          onClick={() => setCategoryHint(opt.value)}
                          className={`relative flex flex-col overflow-hidden rounded-2xl border-2 p-2 text-left transition-colors ${
                            active
                              ? "border-crimson bg-blush/50"
                              : "border-line bg-cream/60 hover:border-fieldline"
                          }`}
                        >
                          <div className="overflow-hidden rounded-xl bg-cream">
                            {/* eslint-disable-next-line @next/next/no-img-element */}
                            <img
                              src={opt.img}
                              alt={opt.alt}
                              width={640}
                              height={478}
                              fetchPriority="high"
                              className="aspect-[16/9] w-full object-cover"
                            />
                          </div>
                          <div className="mt-2 flex items-center justify-between gap-1 px-0.5">
                            <span className="text-xs font-extrabold text-ink">{opt.title}</span>
                            {active && (
                              <span
                                aria-hidden="true"
                                className="inline-flex h-5 w-5 items-center justify-center rounded-full bg-crimson text-[10px] font-bold text-white"
                              >
                                ✓
                              </span>
                            )}
                          </div>
                          <span className="px-0.5 text-[11px] text-muted">{opt.sub}</span>
                        </button>
                      );
                    })}
                  </div>
                </fieldset>

                {/* 2. Short Damage Description */}
                <div>
                  <label htmlFor="description" className="block text-xs font-extrabold text-ink">
                    Apa yang rusak? *
                  </label>
                  <textarea
                    id="description"
                    required
                    minLength={10}
                    maxLength={2000}
                    rows={3}
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder="Contoh: Proyektor ruang 3.04 mati total, lampu merah berkedip."
                    className="mt-1.5 block w-full rounded-xl border border-fieldline bg-cream px-3.5 py-2.5 text-sm text-ink placeholder:text-muted focus:border-crimson focus:bg-white focus:outline-none"
                  />
                </div>

                {/* 3. Location Input with Pin Icon (matching Confirm Location style) */}
                <div>
                  <div className="flex items-center justify-between gap-2">
                    <label
                      htmlFor="location_note"
                      className="text-xs font-extrabold text-ink"
                    >
                      Lokasi (Gedung / Ruang)
                    </label>
                    <span className="text-[11px] font-medium text-muted">
                      GPS otomatis saat kirim
                    </span>
                  </div>
                  <div className="relative mt-1.5">
                    <span
                      aria-hidden="true"
                      className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-crimson"
                    >
                      <svg
                        className="h-4 w-4"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth={2}
                      >
                        <path
                          strokeLinecap="round"
                          strokeLinejoin="round"
                          d="M15 10.5a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z"
                        />
                        <path
                          strokeLinecap="round"
                          strokeLinejoin="round"
                          d="M19.5 10.5c0 7.142-7.5 11.25-7.5 11.25S4.5 17.642 4.5 10.5a7.5 7.5 0 1 1 15 0Z"
                        />
                      </svg>
                    </span>
                    <input
                      ref={locationNoteRef}
                      id="location_note"
                      type="text"
                      maxLength={300}
                      value={locationNote}
                      onChange={(e) => setLocationNote(e.target.value)}
                      placeholder="Contoh: Gedung TULT Lt. 3, Ruang 3.04"
                      className="block min-h-[46px] w-full rounded-xl border border-fieldline bg-cream py-2.5 pl-9 pr-3.5 text-sm text-ink placeholder:text-muted focus:border-crimson focus:bg-white focus:outline-none"
                    />
                  </div>
                </div>

                {/* 4. Separate Photo & Video Pickers (Minimalist Icon Action Tiles) */}
                <div>
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-xs font-extrabold text-ink">
                      Bukti Foto / Video *
                    </span>
                    <span className="rounded-lg bg-stonewarm px-2 py-0.5 text-[11px] font-bold text-ink">
                      {totalSelectedFiles}/{MAX_EVIDENCE_FILES} file
                    </span>
                  </div>
                  <p className="mt-0.5 text-[11px] text-muted">
                    Minimal 1 file (foto saja, video saja, atau keduanya; masing-masing opsional).
                  </p>

                  <div className="mt-2 grid grid-cols-2 gap-2.5">
                    <label
                      htmlFor="evidence_photos"
                      className={`flex min-h-[54px] items-center gap-2.5 rounded-xl border border-fieldline bg-cream px-3 py-2 transition-colors focus-within:ring-2 focus-within:ring-crimson hover:bg-stonewarm ${
                        isBusy || totalSelectedFiles >= MAX_EVIDENCE_FILES
                          ? "cursor-not-allowed opacity-50"
                          : ""
                      }`}
                    >
                      <span
                        aria-hidden="true"
                        className="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-crimson text-white"
                      >
                        <svg
                          className="h-4 w-4"
                          viewBox="0 0 24 24"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth={2}
                        >
                          <path
                            strokeLinecap="round"
                            strokeLinejoin="round"
                            d="M6.827 6.175A2.31 2.31 0 0 1 5.186 7.23c-.38.054-.757.112-1.134.175C2.999 7.58 2.25 8.507 2.25 9.574V18a2.25 2.25 0 0 0 2.25 2.25h15A2.25 2.25 0 0 0 21.75 18V9.574c0-1.067-.75-1.994-1.802-2.169a47.865 47.865 0 0 0-1.134-.175 2.31 2.31 0 0 1-1.64-1.055l-.822-1.316a2.192 2.192 0 0 0-1.736-1.039 48.774 48.774 0 0 0-5.232 0 2.192 2.192 0 0 0-1.736 1.039l-.821 1.316Z"
                          />
                          <path
                            strokeLinecap="round"
                            strokeLinejoin="round"
                            d="M16.5 12.75a4.5 4.5 0 1 1-9 0 4.5 4.5 0 0 1 9 0Z"
                          />
                        </svg>
                      </span>
                      <span className="min-w-0">
                        <span className="block text-xs font-extrabold text-ink">Tambah Foto</span>
                        <span className="block text-[10px] text-muted">Maks. 5 MB</span>
                      </span>
                      <input
                        id="evidence_photos"
                        type="file"
                        accept="image/jpeg,image/png,image/webp"
                        multiple
                        disabled={isBusy || totalSelectedFiles >= MAX_EVIDENCE_FILES}
                        onChange={handlePhotoChange}
                        className="sr-only"
                      />
                    </label>

                    <label
                      htmlFor="evidence_videos"
                      className={`flex min-h-[54px] items-center gap-2.5 rounded-xl border border-fieldline bg-cream px-3 py-2 transition-colors focus-within:ring-2 focus-within:ring-crimson hover:bg-stonewarm ${
                        isBusy || totalSelectedFiles >= MAX_EVIDENCE_FILES
                          ? "cursor-not-allowed opacity-50"
                          : ""
                      }`}
                    >
                      <span
                        aria-hidden="true"
                        className="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-ink text-white"
                      >
                        <svg
                          className="h-4 w-4"
                          viewBox="0 0 24 24"
                          fill="none"
                          stroke="currentColor"
                          strokeWidth={2}
                        >
                          <path
                            strokeLinecap="round"
                            strokeLinejoin="round"
                            d="m15.75 10.5 4.72-4.72a.75.75 0 0 1 1.28.53v11.38a.75.75 0 0 1-1.28.53l-4.72-4.72M4.5 18.75h9a2.25 2.25 0 0 0 2.25-2.25v-9a2.25 2.25 0 0 0-2.25-2.25h-9A2.25 2.25 0 0 0 2.25 7.5v9a2.25 2.25 0 0 0 2.25 2.25Z"
                          />
                        </svg>
                      </span>
                      <span className="min-w-0">
                        <span className="block text-xs font-extrabold text-ink">Tambah Video</span>
                        <span className="block text-[10px] text-muted">Maks. 25 MB</span>
                      </span>
                      <input
                        id="evidence_videos"
                        type="file"
                        accept="video/mp4,video/webm"
                        multiple
                        disabled={isBusy || totalSelectedFiles >= MAX_EVIDENCE_FILES}
                        onChange={handleVideoChange}
                        className="sr-only"
                      />
                    </label>
                  </div>

                  {/* Photo Previews */}
                  {photos.length > 0 && (
                    <div className="mt-3 grid grid-cols-2 gap-2.5 sm:grid-cols-3">
                      {photos.map((p, idx) => (
                        <div
                          key={`${p.file.name}-${idx}`}
                          className="relative overflow-hidden rounded-xl border border-line bg-cream"
                        >
                          {/* eslint-disable-next-line @next/next/no-img-element */}
                          <img
                            src={p.previewUrl}
                            alt={p.file.name}
                            width={320}
                            height={192}
                            className="h-24 w-full object-cover"
                          />
                          <button
                            type="button"
                            aria-label={`Hapus foto ${p.file.name}`}
                            onClick={() => handleRemovePhoto(idx)}
                            className="absolute right-1.5 top-1.5 inline-flex h-7 w-7 items-center justify-center rounded-lg bg-ink/85 text-xs font-bold text-white hover:bg-crimson"
                          >
                            ✕
                          </button>
                          <div className="flex items-center justify-between gap-1 bg-white px-2 py-1 text-[10px] text-muted">
                            <span className="truncate font-medium text-ink">{p.file.name}</span>
                            <span className="shrink-0">{formatFileSize(p.file.size)}</span>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}

                  {/* Video Previews with Playback Controls */}
                  {videos.length > 0 && (
                    <div className="mt-3 space-y-2.5">
                      {videos.map((v, idx) => (
                        <div
                          key={`${v.file.name}-${idx}`}
                          className="overflow-hidden rounded-xl border border-line bg-ink"
                        >
                          <video
                            src={v.previewUrl}
                            controls
                            preload="metadata"
                            playsInline
                            width={480}
                            height={270}
                            className="aspect-video max-h-48 w-full bg-ink object-contain"
                          />
                          <div className="flex items-center justify-between gap-2 bg-white px-3 py-2 text-xs">
                            <div className="min-w-0">
                              <div className="truncate font-bold text-ink">{v.file.name}</div>
                              <div className="text-[11px] text-muted">
                                Video · {formatFileSize(v.file.size)}
                              </div>
                            </div>
                            <button
                              type="button"
                              onClick={() => handleRemoveVideo(idx)}
                              className="inline-flex min-h-[36px] shrink-0 items-center rounded-lg border border-crimson/50 bg-blush px-3 py-1 text-xs font-bold text-crimson-dark hover:bg-crimson hover:text-white"
                            >
                              Hapus
                            </button>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                {/* GPS Fallback Alert */}
                {gpsFailure && (
                  <div
                    role="alert"
                    className="rounded-2xl border border-[#D97706] bg-[#FEF3C7] p-3.5 text-xs text-[#78350F]"
                  >
                    <div className="font-extrabold">{gpsFailure.title}</div>
                    <p className="mt-1 leading-relaxed">{gpsFailure.message}</p>
                    <div className="mt-3 flex flex-wrap gap-2">
                      {gpsFailure.reason !== "UNSUPPORTED" && (
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() => void runReportSubmission("auto_gps")}
                          className="inline-flex min-h-[44px] items-center rounded-xl border border-[#B45309] bg-white px-3.5 py-2 text-xs font-bold text-[#78350F] hover:bg-[#FDE68A] disabled:opacity-50"
                        >
                          Coba GPS Lagi
                        </button>
                      )}
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => void runReportSubmission("manual_without_gps")}
                        className="inline-flex min-h-[44px] items-center rounded-xl bg-ink px-3.5 py-2 text-xs font-bold text-white hover:bg-black disabled:opacity-50"
                      >
                        Kirim Tanpa GPS
                      </button>
                    </div>
                  </div>
                )}

                <button
                  type="submit"
                  disabled={isBusy}
                  className="min-h-[48px] w-full rounded-xl bg-crimson px-4 py-3 text-sm font-extrabold text-white transition-colors hover:bg-crimson-dark active:bg-crimson-deep disabled:opacity-50"
                >
                  {submitStage === "capturing_gps"
                    ? "Mengambil lokasi GPS..."
                    : submitStage === "submitting"
                      ? "Mengirim laporan..."
                      : IS_DEMO_MODE
                        ? "Kirim Laporan (Simulasi Lokal)"
                        : "Kirim Laporan"}
                </button>

                {IS_DEMO_MODE && (
                  <p className="text-center text-[11px] font-medium text-muted">
                    Mode pratinjau UI: laporan yang dikirim hanya disimpan sementara di memori
                    browser dan akan hilang saat halaman dimuat ulang.
                  </p>
                )}
              </form>
            </div>
          </section>

          {/* Right Column: Thumbnail-Backed Reports List, Notifications & Detail */}
          <section
            className={`space-y-6 lg:col-span-7 ${
              mobileSection === "list" ? "block" : "hidden lg:block"
            }`}
          >
            <div className="rounded-3xl border border-line bg-white p-5 shadow-sm sm:p-6">
              <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line pb-4">
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => setActiveTab("reports")}
                    className={`min-h-[44px] rounded-xl px-3.5 py-2 text-xs font-extrabold transition-colors ${
                      activeTab === "reports"
                        ? "bg-crimson text-white"
                        : "bg-cream text-ink hover:bg-stonewarm"
                    }`}
                  >
                    Laporan Saya ({totalReports})
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setActiveTab("notifications");
                      void loadNotifications();
                    }}
                    className={`inline-flex min-h-[44px] items-center gap-1.5 rounded-xl px-3.5 py-2 text-xs font-extrabold transition-colors ${
                      activeTab === "notifications"
                        ? "bg-crimson text-white"
                        : "bg-cream text-ink hover:bg-stonewarm"
                    }`}
                  >
                    <span>Notifikasi</span>
                    {unreadNotifCount > 0 ? (
                      <span
                        className={`rounded-md px-1.5 py-0.5 text-[11px] font-extrabold ${
                          activeTab === "notifications"
                            ? "bg-white text-crimson-dark"
                            : "bg-crimson text-white"
                        }`}
                      >
                        {unreadNotifCount}
                      </span>
                    ) : (
                      <span>({notifications.length})</span>
                    )}
                  </button>
                </div>

                <div className="flex items-center gap-2">
                  <select
                    aria-label="Filter status laporan"
                    value={statusFilter}
                    onChange={(e) => {
                      const val = e.target.value;
                      setStatusFilter(val);
                      setPage(1);
                      void loadReports(1, val);
                    }}
                    className="min-h-[44px] rounded-xl border border-fieldline bg-cream px-3 py-2 text-xs font-semibold text-ink"
                  >
                    <option value="">Semua Status</option>
                    <option value="SUBMITTED">Terkirim</option>
                    <option value="NEEDS_REVIEW">Perlu Ditinjau</option>
                    <option value="DISPATCHED">Menunggu Teknisi</option>
                    <option value="ASSIGNED">Ditugaskan</option>
                    <option value="IN_PROGRESS">Dikerjakan</option>
                    <option value="COMPLETED">Selesai</option>
                    <option value="REJECTED">Ditolak</option>
                  </select>
                  <button
                    type="button"
                    onClick={() => {
                      void loadReports(page, statusFilter);
                      void loadNotifications();
                      if (selectedReport) void loadReportDetail(selectedReport.id);
                    }}
                    disabled={loadingReports || loadingNotifs}
                    className="min-h-[44px] rounded-xl border border-fieldline bg-white px-3.5 py-2 text-xs font-bold text-ink hover:bg-stonewarm disabled:opacity-50"
                  >
                    {loadingReports || loadingNotifs ? "Memuat..." : "Segarkan"}
                  </button>
                </div>
              </div>

              {activeTab === "notifications" ? (
                <div className="mt-4 space-y-2.5">
                  {loadingNotifs && notifications.length === 0 ? (
                    <div className="py-8 text-center text-sm font-medium text-muted">
                      Memuat notifikasi...
                    </div>
                  ) : notifications.length === 0 ? (
                    <div className="rounded-2xl border border-dashed border-fieldline px-4 py-8 text-center">
                      <p className="text-sm font-semibold text-ink">Belum ada notifikasi</p>
                      <p className="mt-1 text-xs text-muted">
                        Pembaruan status laporan Anda akan muncul di sini setelah laporan dikirim.
                      </p>
                    </div>
                  ) : (
                    notifications.map((n) => {
                      const isUnread = !n.read_at;
                      return (
                        <div
                          key={n.id}
                          className={`rounded-2xl border p-3.5 transition-colors ${
                            isUnread
                              ? "border-crimson/45 bg-blush/35"
                              : "border-line bg-white"
                          }`}
                        >
                          <div className="flex flex-wrap items-start justify-between gap-2">
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-2">
                                {isUnread && (
                                  <span
                                    aria-label="Belum dibaca"
                                    className="inline-block h-2 w-2 shrink-0 rounded-full bg-crimson"
                                  />
                                )}
                                <span className="text-xs font-extrabold text-ink">
                                  {n.title}
                                </span>
                                {n.ticket_code && (
                                  <span className="font-mono text-[11px] font-bold text-muted">
                                    {n.ticket_code}
                                  </span>
                                )}
                                {n.report_status && <StatusBadge status={n.report_status} />}
                              </div>
                              <p className="mt-1 text-xs text-ink">{n.message}</p>
                              <div className="mt-1.5 text-[11px] text-muted">
                                {formatJakartaDate(n.created_at)}
                              </div>
                            </div>
                          </div>

                          <div className="mt-2.5 flex flex-wrap items-center gap-2">
                            {n.report_id && (
                              <button
                                type="button"
                                onClick={() => {
                                  const targetId = n.report_id;
                                  if (isUnread) {
                                    void handleMarkNotificationRead(n.id);
                                  }
                                  setActiveTab("reports");
                                  if (targetId) {
                                    void loadReportDetail(targetId);
                                  }
                                }}
                                className="min-h-[40px] rounded-xl border border-fieldline bg-white px-3 py-1.5 text-xs font-bold text-ink hover:bg-stonewarm"
                              >
                                Lihat Laporan
                              </button>
                            )}
                            {isUnread ? (
                              <button
                                type="button"
                                disabled={markingNotifId === n.id}
                                onClick={() => void handleMarkNotificationRead(n.id)}
                                className="min-h-[40px] rounded-xl bg-crimson px-3 py-1.5 text-xs font-bold text-white transition-colors hover:bg-crimson-dark disabled:opacity-50"
                              >
                                {markingNotifId === n.id ? "Menyimpan..." : "Tandai dibaca"}
                              </button>
                            ) : (
                              <span className="text-[11px] font-semibold text-muted">
                                Sudah dibaca
                              </span>
                            )}
                          </div>
                        </div>
                      );
                    })
                  )}
                </div>
              ) : (
                <div className="mt-4 space-y-3">
                  {loadingReports && reports.length === 0 ? (
                    <div className="py-8 text-center text-sm font-medium text-muted">
                      Memuat daftar laporan Anda...
                    </div>
                  ) : reports.length === 0 ? (
                    <div className="rounded-2xl border border-dashed border-fieldline px-4 py-9 text-center">
                      <p className="text-sm font-bold text-ink">
                        {statusFilter
                          ? "Tidak ada laporan pada status ini"
                          : "Belum ada laporan kerusakan"}
                      </p>
                      <p className="mt-1 text-xs text-muted">
                        {statusFilter
                          ? "Ubah filter status untuk melihat laporan lainnya."
                          : "Gunakan formulir Lapor Kerusakan untuk mengirim laporan pertama Anda."}
                      </p>
                      {!statusFilter && (
                        <button
                          type="button"
                          onClick={() => setMobileSection("form")}
                          className="mt-4 inline-flex min-h-[44px] items-center rounded-xl bg-crimson px-4 py-2 text-xs font-extrabold text-white lg:hidden"
                        >
                          Buat Laporan Baru
                        </button>
                      )}
                    </div>
                  ) : (
                    reports.map((rep) => (
                      <button
                        key={rep.id}
                        type="button"
                        onClick={() => void loadReportDetail(rep.id)}
                        className={`flex w-full items-start gap-3.5 rounded-2xl border-2 p-3.5 text-left transition-colors ${
                          selectedReport?.id === rep.id
                            ? "border-crimson bg-blush/35"
                            : "border-line bg-white hover:border-fieldline"
                        }`}
                      >
                        {/* Thumbnail card matching Pet school nearby list in referensi web ui.jpg */}
                        {/* eslint-disable-next-line @next/next/no-img-element */}
                        <img
                          src={categoryThumbnail(rep.location_category)}
                          alt=""
                          width={160}
                          height={120}
                          loading="lazy"
                          className="h-16 w-16 shrink-0 rounded-xl border border-line object-cover sm:h-20 sm:w-20"
                        />

                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="font-mono text-xs font-extrabold text-ink">
                                {rep.ticket_code}
                              </span>
                              <StatusBadge status={rep.status} />
                            </div>
                            <span className="text-[11px] text-muted">
                              {formatJakartaDate(rep.created_at)}
                            </span>
                          </div>

                          <p className="mt-1.5 line-clamp-2 text-sm font-medium text-ink">
                            {rep.description}
                          </p>

                          <div className="mt-2 flex flex-wrap items-center gap-2">
                            <CategoryBadge category={rep.location_category} />
                            <PriorityBadge
                              score={rep.priority_score}
                              source={rep.priority_source}
                            />
                            {rep.location_note && (
                              <span className="truncate text-xs text-muted">
                                {rep.location_note}
                              </span>
                            )}
                          </div>
                        </div>
                      </button>
                    ))
                  )}
                </div>
              )}
            </div>

            {/* Selected Report Detail & Timeline */}
            {selectedReport && (
              <div className="rounded-3xl border border-line bg-white p-5 shadow-sm sm:p-6">
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-4">
                  <div>
                    <div className="flex flex-wrap items-center gap-2">
                      <h2 className="text-base font-extrabold text-ink">
                        Detail {selectedReport.ticket_code}
                      </h2>
                      <StatusBadge status={selectedReport.status} />
                      <AIStatusBadge status={selectedReport.ai_status} />
                    </div>
                    <p className="mt-0.5 text-xs text-muted">
                      Dibuat {formatJakartaDate(selectedReport.created_at)}
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={() => void loadReportDetail(selectedReport.id)}
                    disabled={loadingDetail}
                    className="min-h-[44px] rounded-xl border border-fieldline bg-white px-3.5 py-2 text-xs font-bold text-ink hover:bg-stonewarm disabled:opacity-50"
                  >
                    {loadingDetail ? "Memuat..." : "Perbarui"}
                  </button>
                </div>

                <div className="mt-4 space-y-4 text-sm">
                  <div>
                    <div className="text-xs font-bold text-muted">Deskripsi</div>
                    <p className="mt-1 whitespace-pre-line text-ink">
                      {selectedReport.description}
                    </p>
                  </div>

                  <div className="grid gap-3 rounded-2xl border border-line bg-cream/70 p-4 sm:grid-cols-2">
                    <div>
                      <div className="text-xs font-bold text-muted">Kategori & Prioritas</div>
                      <div className="mt-1.5 flex flex-wrap gap-1.5">
                        <CategoryBadge category={selectedReport.location_category} />
                        <PriorityBadge
                          score={selectedReport.priority_score}
                          source={selectedReport.priority_source}
                        />
                      </div>
                      {selectedReport.damage_summary && (
                        <p className="mt-2 text-xs text-ink">
                          <span className="font-bold">Ringkasan:</span>{" "}
                          {selectedReport.damage_summary}
                        </p>
                      )}
                    </div>

                    <div>
                      <div className="text-xs font-bold text-muted">Lokasi & Teknisi</div>
                      <p className="mt-1 text-xs font-semibold text-ink">
                        {selectedReport.location.note || "Tanpa catatan lokasi"}
                      </p>
                      {selectedReport.location.maps_url ? (
                        <a
                          href={selectedReport.location.maps_url}
                          target="_blank"
                          rel="noreferrer"
                          className="mt-1.5 inline-flex min-h-[36px] items-center gap-1 text-xs font-extrabold text-crimson underline hover:text-crimson-dark"
                        >
                          <span>Buka titik lokasi di Google Maps</span>
                        </a>
                      ) : (
                        <p className="mt-1 text-xs text-muted">
                          Tanpa koordinat GPS (menggunakan catatan lokasi manual)
                        </p>
                      )}
                      <div className="mt-2 text-xs text-ink">
                        <span className="font-bold">Teknisi:</span>{" "}
                        {selectedReport.assignee ? selectedReport.assignee.full_name : "Menunggu"}
                      </div>
                    </div>
                  </div>

                  {/* Attachments BEFORE & AFTER */}
                  <div>
                    <div className="text-xs font-bold text-muted">
                      Bukti Lampiran ({selectedReport.attachments?.length || 0})
                    </div>
                    {!selectedReport.attachments || selectedReport.attachments.length === 0 ? (
                      <p className="mt-1 text-xs text-muted">Tidak ada lampiran bukti.</p>
                    ) : (
                      <div className="mt-2 grid grid-cols-2 gap-3 sm:grid-cols-3">
                        {selectedReport.attachments.map((att) =>
                          isVideoMimeType(att.mime_type) ? (
                            <div
                              key={att.id}
                              className="col-span-2 overflow-hidden rounded-2xl border border-line bg-ink"
                            >
                              <video
                                src={att.url}
                                controls
                                preload="metadata"
                                playsInline
                                width={480}
                                height={270}
                                className="aspect-video max-h-56 w-full bg-ink object-contain"
                              />
                              <div className="flex flex-wrap items-center justify-between gap-2 bg-white px-3 py-2 text-xs">
                                <div className="flex items-center gap-1.5">
                                  <span className="rounded-lg bg-blush px-2 py-0.5 font-bold text-crimson-dark">
                                    Video · {formatAttachmentKindLabel(att.kind)}
                                  </span>
                                  <span className="text-muted">
                                    {formatFileSize(att.size_bytes)}
                                  </span>
                                </div>
                                <a
                                  href={att.url}
                                  target="_blank"
                                  rel="noreferrer"
                                  className="font-bold text-crimson underline hover:text-crimson-dark"
                                >
                                  Buka penuh
                                </a>
                              </div>
                            </div>
                          ) : (
                            <a
                              key={att.id}
                              href={att.url}
                              target="_blank"
                              rel="noreferrer"
                              className="group overflow-hidden rounded-2xl border border-line bg-cream"
                            >
                              {/* eslint-disable-next-line @next/next/no-img-element */}
                              <img
                                src={att.url}
                                alt={att.original_filename || att.kind}
                                width={320}
                                height={224}
                                className="h-28 w-full object-cover"
                              />
                              <div className="flex items-center justify-between bg-white px-2.5 py-1.5 text-[11px]">
                                <span
                                  className={`rounded-lg px-1.5 py-0.5 font-bold ${
                                    att.kind === "AFTER"
                                      ? "bg-[#D1FAE5] text-[#065F46]"
                                      : "bg-blush text-crimson-dark"
                                  }`}
                                >
                                  {formatAttachmentKindLabel(att.kind)}
                                </span>
                                <span className="truncate text-muted">
                                  {formatFileSize(att.size_bytes)}
                                </span>
                              </div>
                            </a>
                          )
                        )}
                      </div>
                    )}
                  </div>

                  {/* Timeline Status History */}
                  <div>
                    <div className="text-xs font-bold text-muted">
                      Riwayat Status ({history.length})
                    </div>
                    <ol className="mt-3 space-y-3 border-l-2 border-line pl-4">
                      {history.map((h) => (
                        <li key={h.id} className="relative text-xs">
                          <span className="absolute -left-[21px] top-1 h-2.5 w-2.5 rounded-full bg-crimson" />
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="font-bold text-ink">
                              {h.from_status
                                ? `${formatStatusLabel(h.from_status)} ke ${formatStatusLabel(h.to_status)}`
                                : formatStatusLabel(h.to_status)}
                            </span>
                            <span className="rounded-lg bg-stonewarm px-2 py-0.5 text-[11px] font-semibold text-ink">
                              {formatActorLabel(h.actor_type)}
                            </span>
                            <span className="text-muted">
                              {formatJakartaDate(h.created_at)}
                            </span>
                          </div>
                          {h.note && <p className="mt-0.5 text-muted">{h.note}</p>}
                        </li>
                      ))}
                    </ol>
                  </div>
                </div>
              </div>
            )}
          </section>
        </div>
      </main>

      {/* Floating Customer Service WhatsApp button (Reporter only) */}
      <a
        href="https://wa.me/6282318645112?s=t"
        target="_blank"
        rel="noopener noreferrer"
        aria-label="Hubungi Customer Service via WhatsApp 0823-1864-5112 jika ada gangguan atau bug website"
        title="Ada gangguan atau bug website? Hubungi CS via WhatsApp (0823-1864-5112)"
        className="fixed bottom-4 right-4 z-40 inline-flex min-h-[46px] items-center gap-2.5 rounded-full border border-fieldline bg-white py-2 pl-2.5 pr-4 text-ink shadow-md transition-colors hover:border-[#15803D] hover:bg-cream focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[#15803D] focus-visible:ring-offset-2 sm:bottom-6 sm:right-6"
      >
        <span
          aria-hidden="true"
          className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-[#15803D] text-white"
        >
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
            className="h-4 w-4"
          >
            <path d="M21 11.5a8.38 8.38 0 0 1-.9 3.8 8.5 8.5 0 0 1-7.6 4.7 8.38 8.38 0 0 1-3.8-.9L3 21l1.9-5.7a8.38 8.38 0 0 1-.9-3.8 8.5 8.5 0 0 1 4.7-7.6 8.38 8.38 0 0 1 3.8-.9h.5a8.48 8.48 0 0 1 8 8v.5z" />
          </svg>
        </span>
        <span className="flex flex-col leading-tight">
          <span className="text-xs font-extrabold text-ink">CS Gangguan</span>
          <span className="hidden text-[11px] font-semibold text-muted sm:inline">
            0823-1864-5112
          </span>
        </span>
      </a>
    </div>
  );
}
