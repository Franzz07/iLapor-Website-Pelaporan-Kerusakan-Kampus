"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import {
  api,
  ApiError,
  AuthUser,
  LocationCategory,
  ReportItem,
  ReportStatus,
  StatusHistoryEntry,
} from "@/lib/api";
import {
  createReportSubmitter,
  GeoCaptureResult,
  ReportSubmitStage,
} from "@/lib/geolocation";
import { TopNavbar } from "@/components/navbar";
import {
  AIStatusBadge,
  CategoryBadge,
  formatActorLabel,
  formatAttachmentKindLabel,
  formatJakartaDate,
  formatStatusLabel,
  PriorityBadge,
  StatusBadge,
} from "@/components/badges";

interface PhotoPreview {
  file: File;
  previewUrl: string;
}

export default function ReporterDashboardPage() {
  const router = useRouter();
  const [user, setUser] = useState<AuthUser | null>(null);
  const [authChecking, setAuthChecking] = useState(true);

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
  const [photos, setPhotos] = useState<PhotoPreview[]>([]);
  const [submitStage, setSubmitStage] = useState<ReportSubmitStage>("idle");
  const [gpsFailure, setGpsFailure] = useState<Extract<GeoCaptureResult, { ok: false }> | null>(
    null
  );
  const submitterRef = useRef(createReportSubmitter());
  const locationNoteRef = useRef<HTMLInputElement | null>(null);

  // Global notifications & messages
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [successNotice, setSuccessNotice] = useState<{
    message: string;
    withoutGps: boolean;
  } | null>(null);
  const [activeTab, setActiveTab] = useState<"reports" | "notifications">("reports");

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
        setErrorMsg(err instanceof Error ? err.message : "Gagal memuat daftar laporan.");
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
      setErrorMsg(err instanceof Error ? err.message : "Gagal memuat detail laporan.");
    } finally {
      setLoadingDetail(false);
    }
  }, []);

  useEffect(() => {
    let active = true;
    api
      .getMe()
      .then(async (u) => {
        if (!active) return;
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
      })
      .catch(() => {
        if (active) router.replace("/login");
      });
    return () => {
      active = false;
    };
  }, [router, loadReports]);

  const handlePhotoChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const fileList = e.target.files;
    if (!fileList) return;
    const nextFiles = Array.from(fileList);
    if (photos.length + nextFiles.length > 3) {
      setErrorMsg("Maksimal 3 foto kondisi awal yang dapat diunggah per laporan.");
      return;
    }
    const added: PhotoPreview[] = nextFiles.map((file) => ({
      file,
      previewUrl: URL.createObjectURL(file),
    }));
    setPhotos((prev) => [...prev, ...added]);
    e.target.value = "";
  };

  const handleRemovePhoto = (idx: number) => {
    setPhotos((prev) => {
      const target = prev[idx];
      if (target) URL.revokeObjectURL(target.previewUrl);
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
        message: outcome.confirmationMessage,
        withoutGps: !outcome.includedGps,
      });
      setDescription("");
      setLocationNote("");
      photos.forEach((p) => URL.revokeObjectURL(p.previewUrl));
      setPhotos([]);

      await loadReports(1, statusFilter);
      await loadReportDetail(outcome.report.id);
    } catch (err) {
      if (err instanceof ApiError) {
        const details =
          err.details.length > 0
            ? " (" + err.details.map((d) => `${d.field}: ${d.message}`).join(", ") + ")"
            : "";
        setErrorMsg(err.message + details);
      } else {
        setErrorMsg("Gagal mengirim laporan kerusakan.");
      }
    }
  };

  const handleCreateReport = async (e: React.FormEvent) => {
    e.preventDefault();
    await runReportSubmission("auto_gps");
  };

  const isBusy = submitStage !== "idle";

  const inAppNotifications = useMemo(() => {
    return reports.map((rep) => {
      let title = `Laporan ${rep.ticket_code} diterima`;
      let body = "Laporan Anda telah tercatat dan sedang menunggu klasifikasi.";
      let tone = "border-slate-200 bg-white";

      switch (rep.status) {
        case "DISPATCHED":
          title = `${rep.ticket_code} diteruskan ke Teknisi`;
          body =
            rep.damage_summary ||
            "Klasifikasi selesai; laporan sedang menunggu teknisi mengambil tugas.";
          tone = "border-blue-200 bg-blue-50/50";
          break;
        case "NEEDS_REVIEW":
          title = `${rep.ticket_code} sedang ditinjau Admin`;
          body = "Laporan Anda sedang dalam antrean peninjauan klasifikasi oleh Admin.";
          tone = "border-amber-200 bg-amber-50/50";
          break;
        case "ASSIGNED":
          title = `${rep.ticket_code} diambil oleh Teknisi`;
          body = `Teknisi ${rep.assignee?.full_name || "Fasilitas"} telah menerima laporan Anda.`;
          tone = "border-indigo-200 bg-indigo-50/50";
          break;
        case "IN_PROGRESS":
          title = `${rep.ticket_code} sedang dikerjakan`;
          body = `Teknisi ${rep.assignee?.full_name || "Fasilitas"} sedang melakukan perbaikan di lokasi.`;
          tone = "border-purple-200 bg-purple-50/50";
          break;
        case "COMPLETED":
          title = `${rep.ticket_code} telah selesai diperbaiki`;
          body = "Perbaikan fasilitas telah selesai beserta foto hasil perbaikan.";
          tone = "border-emerald-200 bg-emerald-50/50";
          break;
        case "REJECTED":
          title = `${rep.ticket_code} ditolak oleh Admin`;
          body = "Laporan ditandai tidak valid atau duplikat oleh Admin.";
          tone = "border-red-200 bg-red-50/50";
          break;
      }
      return {
        id: rep.id,
        ticketCode: rep.ticket_code,
        status: rep.status,
        title,
        body,
        updatedAt: rep.updated_at,
        tone,
      };
    });
  }, [reports]);

  if (authChecking || !user) {
    return (
      <main className="flex min-h-screen items-center justify-center bg-slate-50 p-6">
        <div className="rounded-xl border border-slate-200 bg-white px-6 py-4 text-sm text-slate-600 shadow-sm">
          Memuat halaman Pelapor...
        </div>
      </main>
    );
  }

  return (
    <div className="min-h-screen bg-slate-50">
      <TopNavbar user={user} activeRole="REPORTER" />

      <main className="mx-auto max-w-7xl px-4 py-8 sm:px-6">
        {errorMsg && (
          <div
            role="alert"
            className="mb-6 flex items-center justify-between rounded-xl border border-red-200 bg-red-50 px-4 py-3 text-xs font-medium text-red-800"
          >
            <span>{errorMsg}</span>
            <button
              type="button"
              onClick={() => setErrorMsg(null)}
              className="ml-4 font-bold text-red-900"
            >
              ✕
            </button>
          </div>
        )}

        {successNotice && (
          <div
            role="status"
            className={`mb-6 flex items-center justify-between rounded-xl border px-4 py-3 text-xs font-medium ${
              successNotice.withoutGps
                ? "border-amber-200 bg-amber-50 text-amber-900"
                : "border-emerald-200 bg-emerald-50 text-emerald-900"
            }`}
          >
            <span>{successNotice.message}</span>
            <button
              type="button"
              onClick={() => setSuccessNotice(null)}
              className={`ml-4 font-bold ${
                successNotice.withoutGps ? "text-amber-900" : "text-emerald-900"
              }`}
            >
              ✕
            </button>
          </div>
        )}

        <div className="grid gap-8 lg:grid-cols-12">
          {/* Left Column: Report Creation Form */}
          <section className="lg:col-span-5">
            <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
              <h1 className="text-lg font-bold text-slate-900">
                Buat Laporan Kerusakan
              </h1>
              <p className="mt-1 text-xs text-slate-500">
                Isi informasi fasilitas yang rusak, tambahkan lokasi, lalu unggah foto bukti.
              </p>

              <form onSubmit={(e) => void handleCreateReport(e)} className="mt-5 space-y-4">
                <div>
                  <label
                    htmlFor="category_hint"
                    className="block text-xs font-semibold text-slate-700"
                  >
                    Kategori Fasilitas
                  </label>
                  <select
                    id="category_hint"
                    value={categoryHint}
                    onChange={(e) => setCategoryHint(e.target.value as LocationCategory)}
                    className="mt-1.5 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm text-slate-900 focus:border-slate-900 focus:outline-none"
                  >
                    <option value="CLASSROOM">
                      Fasilitas Ruang Kelas (AC, Proyektor, Papan Tulis, Kursi)
                    </option>
                    <option value="PUBLIC_INFRASTRUCTURE">
                      Infrastruktur Umum (Toilet, Lift, Koridor, Taman, Jalan)
                    </option>
                  </select>
                </div>

                <div>
                  <label
                    htmlFor="description"
                    className="block text-xs font-semibold text-slate-700"
                  >
                    Deskripsi Kerusakan *
                  </label>
                  <textarea
                    id="description"
                    required
                    minLength={10}
                    maxLength={2000}
                    rows={4}
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder="Contoh: Proyektor di ruang kuliah 3.04 tidak menyala sejak pagi, lampu indikator berkedip merah..."
                    className="mt-1.5 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm text-slate-900 focus:border-slate-900 focus:outline-none"
                  />
                </div>

                <div>
                  <label
                    htmlFor="location_note"
                    className="block text-xs font-semibold text-slate-700"
                  >
                    Catatan Lokasi (Gedung / Lantai / Ruang)
                  </label>
                  <input
                    ref={locationNoteRef}
                    id="location_note"
                    type="text"
                    maxLength={300}
                    value={locationNote}
                    onChange={(e) => setLocationNote(e.target.value)}
                    placeholder="Contoh: Gedung TULT Lantai 3, Ruang 3.04"
                    className="mt-1.5 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm text-slate-900 focus:border-slate-900 focus:outline-none"
                  />
                  <p className="mt-1 text-[11px] text-slate-500">
                    Lokasi GPS akan diambil otomatis saat laporan dikirim. Catatan ini membantu
                    memperjelas lokasi atau digunakan jika GPS tidak tersedia.
                  </p>
                </div>

                <div>
                  <label className="block text-xs font-semibold text-slate-700">
                    Foto Bukti Kerusakan (Maksimal 3 Foto, JPEG/PNG/WebP ≤ 5 MB)
                  </label>
                  <input
                    type="file"
                    accept="image/jpeg,image/png,image/webp"
                    multiple
                    onChange={handlePhotoChange}
                    className="mt-1.5 block w-full text-xs text-slate-600 file:mr-3 file:rounded-lg file:border-0 file:bg-slate-900 file:px-3 file:py-1.5 file:text-xs file:font-semibold file:text-white hover:file:bg-slate-800"
                  />

                  {photos.length > 0 && (
                    <div className="mt-3 grid grid-cols-3 gap-2">
                      {photos.map((p, idx) => (
                        <div
                          key={`${p.file.name}-${idx}`}
                          className="relative overflow-hidden rounded-lg border border-slate-200 bg-slate-100"
                        >
                          {/* eslint-disable-next-line @next/next/no-img-element */}
                          <img
                            src={p.previewUrl}
                            alt={p.file.name}
                            className="h-24 w-full object-cover"
                          />
                          <button
                            type="button"
                            onClick={() => handleRemovePhoto(idx)}
                            className="absolute right-1 top-1 rounded-full bg-slate-900/80 px-1.5 py-0.5 text-[10px] font-bold text-white"
                          >
                            ✕
                          </button>
                          <div className="truncate bg-white px-1.5 py-1 text-[10px] text-slate-600">
                            {p.file.name}
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                {gpsFailure && (
                  <div
                    role="alert"
                    className="rounded-xl border border-amber-200 bg-amber-50 p-4 text-xs text-amber-950"
                  >
                    <div className="font-semibold text-amber-900">{gpsFailure.title}</div>
                    <p className="mt-1 leading-relaxed text-amber-800">{gpsFailure.message}</p>
                    <div className="mt-3 flex flex-wrap gap-2">
                      {gpsFailure.reason !== "UNSUPPORTED" && (
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() => void runReportSubmission("auto_gps")}
                          className="rounded-lg border border-amber-300 bg-white px-3 py-1.5 text-xs font-semibold text-amber-900 hover:bg-amber-100 disabled:opacity-50"
                        >
                          Coba Ambil GPS Lagi
                        </button>
                      )}
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => void runReportSubmission("manual_without_gps")}
                        className="rounded-lg bg-slate-900 px-3 py-1.5 text-xs font-semibold text-white hover:bg-slate-800 disabled:opacity-50"
                      >
                        Kirim Tanpa GPS
                      </button>
                    </div>
                  </div>
                )}

                <button
                  type="submit"
                  disabled={isBusy}
                  className="w-full rounded-xl bg-slate-900 px-4 py-2.5 text-sm font-semibold text-white shadow-sm hover:bg-slate-800 disabled:opacity-50"
                >
                  {submitStage === "capturing_gps"
                    ? "Mengambil lokasi GPS..."
                    : submitStage === "submitting"
                      ? "Mengirim Laporan..."
                      : "Kirim Laporan Kerusakan"}
                </button>
              </form>
            </div>
          </section>

          {/* Right Column: Reports List, In-App Notifications, and Detail Timeline */}
          <section className="space-y-6 lg:col-span-7">
            <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
              <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-200 pb-4">
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => setActiveTab("reports")}
                    className={`rounded-lg px-3 py-1.5 text-xs font-semibold ${
                      activeTab === "reports"
                        ? "bg-slate-900 text-white"
                        : "bg-slate-100 text-slate-700 hover:bg-slate-200"
                    }`}
                  >
                    Laporan Saya ({totalReports})
                  </button>
                  <button
                    type="button"
                    onClick={() => setActiveTab("notifications")}
                    className={`rounded-lg px-3 py-1.5 text-xs font-semibold ${
                      activeTab === "notifications"
                        ? "bg-slate-900 text-white"
                        : "bg-slate-100 text-slate-700 hover:bg-slate-200"
                    }`}
                  >
                    Notifikasi ({inAppNotifications.length})
                  </button>
                </div>

                <div className="flex items-center gap-2">
                  <select
                    aria-label="Filter Status Laporan"
                    value={statusFilter}
                    onChange={(e) => {
                      const val = e.target.value;
                      setStatusFilter(val);
                      setPage(1);
                      void loadReports(1, val);
                    }}
                    className="rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs text-slate-800"
                  >
                    <option value="">Semua Status</option>
                    <option value="SUBMITTED">Terkirim</option>
                    <option value="NEEDS_REVIEW">Perlu Ditinjau</option>
                    <option value="DISPATCHED">Menunggu Teknisi</option>
                    <option value="ASSIGNED">Ditugaskan</option>
                    <option value="IN_PROGRESS">Sedang Dikerjakan</option>
                    <option value="COMPLETED">Selesai</option>
                    <option value="REJECTED">Ditolak</option>
                  </select>
                  <button
                    type="button"
                    onClick={() => {
                      void loadReports(page, statusFilter);
                      if (selectedReport) void loadReportDetail(selectedReport.id);
                    }}
                    disabled={loadingReports}
                    className="rounded-lg border border-slate-300 bg-white px-3 py-1.5 text-xs font-semibold text-slate-700 hover:bg-slate-100"
                  >
                    {loadingReports ? "Memuat..." : "Segarkan"}
                  </button>
                </div>
              </div>

              {activeTab === "notifications" ? (
                <div className="mt-4 space-y-3">
                  <div className="rounded-lg border border-slate-200 bg-slate-50 p-3 text-xs text-slate-700">
                    Menampilkan pembaruan status terkini untuk setiap laporan yang Anda ajukan. Klik
                    salah satu notifikasi untuk melihat detail laporan.
                  </div>
                  {inAppNotifications.length === 0 ? (
                    <div className="py-8 text-center text-sm text-slate-500">
                      Belum ada notifikasi laporan.
                    </div>
                  ) : (
                    inAppNotifications.map((n) => (
                      <div
                        key={n.id}
                        onClick={() => {
                          setActiveTab("reports");
                          void loadReportDetail(n.id);
                        }}
                        className={`cursor-pointer rounded-xl border p-4 transition hover:shadow-sm ${n.tone}`}
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-xs font-bold text-slate-900">{n.title}</span>
                          <StatusBadge status={n.status as ReportStatus} />
                        </div>
                        <p className="mt-1 text-xs text-slate-700">{n.body}</p>
                        <div className="mt-2 text-[11px] text-slate-500">
                          Diperbarui: {formatJakartaDate(n.updatedAt)}
                        </div>
                      </div>
                    ))
                  )}
                </div>
              ) : (
                <div className="mt-4 space-y-3">
                  {loadingReports && reports.length === 0 ? (
                    <div className="py-8 text-center text-sm text-slate-500">
                      Memuat daftar laporan Anda...
                    </div>
                  ) : reports.length === 0 ? (
                    <div className="rounded-xl border border-dashed border-slate-300 py-10 text-center text-sm text-slate-500">
                      Belum ada laporan kerusakan yang ditemukan.
                    </div>
                  ) : (
                    reports.map((rep) => (
                      <div
                        key={rep.id}
                        onClick={() => void loadReportDetail(rep.id)}
                        className={`cursor-pointer rounded-xl border p-4 transition hover:border-slate-400 ${
                          selectedReport?.id === rep.id
                            ? "border-slate-900 bg-slate-50"
                            : "border-slate-200 bg-white"
                        }`}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-2">
                            <span className="font-mono text-xs font-bold text-slate-900">
                              {rep.ticket_code}
                            </span>
                            <StatusBadge status={rep.status} />
                          </div>
                          <span className="text-xs text-slate-500">
                            {formatJakartaDate(rep.created_at)}
                          </span>
                        </div>

                        <p className="mt-2 line-clamp-2 text-sm text-slate-800">
                          {rep.description}
                        </p>

                        <div className="mt-3 flex flex-wrap items-center gap-2">
                          <CategoryBadge category={rep.location_category} />
                          <PriorityBadge
                            score={rep.priority_score}
                            source={rep.priority_source}
                          />
                          {rep.location_note && (
                            <span className="text-xs text-slate-600">
                              {rep.location_note}
                            </span>
                          )}
                        </div>
                      </div>
                    ))
                  )}
                </div>
              )}
            </div>

            {/* Selected Report Detail & Timeline */}
            {selectedReport && (
              <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 pb-4">
                  <div>
                    <div className="flex flex-wrap items-center gap-2">
                      <h2 className="text-base font-bold text-slate-900">
                        Detail Laporan {selectedReport.ticket_code}
                      </h2>
                      <StatusBadge status={selectedReport.status} />
                      <AIStatusBadge status={selectedReport.ai_status} />
                    </div>
                    <p className="mt-0.5 text-xs text-slate-500">
                      Dibuat pada {formatJakartaDate(selectedReport.created_at)}
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={() => void loadReportDetail(selectedReport.id)}
                    disabled={loadingDetail}
                    className="rounded-lg border border-slate-300 px-3 py-1 text-xs font-semibold text-slate-700 hover:bg-slate-100"
                  >
                    {loadingDetail ? "Memuat..." : "Perbarui Detail"}
                  </button>
                </div>

                <div className="mt-4 space-y-4 text-sm">
                  <div>
                    <div className="text-xs font-semibold uppercase text-slate-500">
                      Deskripsi Kerusakan
                    </div>
                    <p className="mt-1 whitespace-pre-line text-slate-900">
                      {selectedReport.description}
                    </p>
                  </div>

                  <div className="grid gap-3 rounded-xl border border-slate-200 bg-slate-50 p-4 sm:grid-cols-2">
                    <div>
                      <div className="text-xs font-semibold uppercase text-slate-500">
                        Kategori & Prioritas
                      </div>
                      <div className="mt-1.5 flex flex-wrap gap-1.5">
                        <CategoryBadge category={selectedReport.location_category} />
                        <PriorityBadge
                          score={selectedReport.priority_score}
                          source={selectedReport.priority_source}
                        />
                      </div>
                      {selectedReport.damage_summary && (
                        <p className="mt-2 text-xs text-slate-700">
                          <strong>Ringkasan:</strong> {selectedReport.damage_summary}
                        </p>
                      )}
                    </div>

                    <div>
                      <div className="text-xs font-semibold uppercase text-slate-500">
                        Lokasi & Teknisi
                      </div>
                      <p className="mt-1 text-xs text-slate-800">
                        {selectedReport.location.note || "Tanpa catatan lokasi"}
                      </p>
                      {selectedReport.location.maps_url ? (
                        <a
                          href={selectedReport.location.maps_url}
                          target="_blank"
                          rel="noreferrer"
                          className="mt-1 inline-block text-xs font-semibold text-blue-700 underline"
                        >
                          Buka Koordinat di Google Maps ↗
                        </a>
                      ) : (
                        <p className="mt-1 text-xs text-slate-500">
                          Koordinat GPS tidak tersedia (menggunakan catatan lokasi manual)
                        </p>
                      )}
                      <div className="mt-2 text-xs text-slate-700">
                        <strong>Teknisi Ditugaskan:</strong>{" "}
                        {selectedReport.assignee ? selectedReport.assignee.full_name : "Belum ada"}
                      </div>
                    </div>
                  </div>

                  {/* Attachments BEFORE & AFTER */}
                  <div>
                    <div className="text-xs font-semibold uppercase text-slate-500">
                      Lampiran Foto ({selectedReport.attachments?.length || 0})
                    </div>
                    {!selectedReport.attachments || selectedReport.attachments.length === 0 ? (
                      <p className="mt-1 text-xs text-slate-500">Tidak ada foto lampiran.</p>
                    ) : (
                      <div className="mt-2 grid grid-cols-2 gap-3 sm:grid-cols-3">
                        {selectedReport.attachments.map((att) => (
                          <a
                            key={att.id}
                            href={att.url}
                            target="_blank"
                            rel="noreferrer"
                            className="group overflow-hidden rounded-xl border border-slate-200 bg-slate-100"
                          >
                            {/* eslint-disable-next-line @next/next/no-img-element */}
                            <img
                              src={att.url}
                              alt={att.original_filename || att.kind}
                              className="h-28 w-full object-cover transition group-hover:scale-105"
                            />
                            <div className="flex items-center justify-between bg-white px-2.5 py-1.5 text-[11px]">
                              <span
                                className={`rounded px-1.5 py-0.5 font-semibold ${
                                  att.kind === "AFTER"
                                    ? "bg-emerald-100 text-emerald-800"
                                    : "bg-blue-100 text-blue-800"
                                }`}
                              >
                                {formatAttachmentKindLabel(att.kind)}
                              </span>
                              <span className="truncate text-slate-500">
                                {Math.round(att.size_bytes / 1024)} KB
                              </span>
                            </div>
                          </a>
                        ))}
                      </div>
                    )}
                  </div>

                  {/* Timeline Status History */}
                  <div>
                    <div className="text-xs font-semibold uppercase text-slate-500">
                      Riwayat Perkembangan Status ({history.length})
                    </div>
                    <ol className="mt-3 space-y-3 border-l-2 border-slate-200 pl-4">
                      {history.map((h) => (
                        <li key={h.id} className="relative text-xs">
                          <span className="absolute -left-[21px] top-1 h-2.5 w-2.5 rounded-full bg-slate-900" />
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="font-semibold text-slate-900">
                              {h.from_status
                                ? `${formatStatusLabel(h.from_status)} → ${formatStatusLabel(h.to_status)}`
                                : formatStatusLabel(h.to_status)}
                            </span>
                            <span className="rounded bg-slate-100 px-1.5 py-0.5 text-[10px] font-medium text-slate-700">
                              {formatActorLabel(h.actor_type)}
                            </span>
                            <span className="text-slate-500">
                              {formatJakartaDate(h.created_at)}
                            </span>
                          </div>
                          {h.note && <p className="mt-0.5 text-slate-600">{h.note}</p>}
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
    </div>
  );
}
