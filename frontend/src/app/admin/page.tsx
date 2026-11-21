"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import {
  api,
  ApiError,
  AuthUser,
  ClassificationChangeEntry,
  LocationCategory,
  ReportItem,
  StatusHistoryEntry,
  TechnicianProfile,
} from "@/lib/api";
import { TopNavbar } from "@/components/navbar";
import {
  AIStatusBadge,
  CategoryBadge,
  formatActorLabel,
  formatAttachmentKindLabel,
  formatCategoryLabel,
  formatJakartaDate,
  formatStatusLabel,
  PriorityBadge,
  StatusBadge,
} from "@/components/badges";

export default function AdminDashboardPage() {
  const router = useRouter();
  const [user, setUser] = useState<AuthUser | null>(null);
  const [authChecking, setAuthChecking] = useState(true);
  const [activeSection, setActiveSection] = useState<"reports" | "technicians">("reports");

  // Reports state & filters
  const [reports, setReports] = useState<ReportItem[]>([]);
  const [totalReports, setTotalReports] = useState(0);
  const [page, setPage] = useState(1);
  const [statusFilter, setStatusFilter] = useState("");
  const [categoryFilter, setCategoryFilter] = useState("");
  const [priorityFilter, setPriorityFilter] = useState("");
  const [searchQuery, setSearchQuery] = useState("");
  const [loadingReports, setLoadingReports] = useState(false);

  // Selected report detail, history, and classification audit
  const [selectedReport, setSelectedReport] = useState<ReportItem | null>(null);
  const [history, setHistory] = useState<StatusHistoryEntry[]>([]);
  const [classChanges, setClassChanges] = useState<ClassificationChangeEntry[]>([]);
  const [loadingDetail, setLoadingDetail] = useState(false);

  // Admin classification override form
  const [editCategory, setEditCategory] = useState<LocationCategory>("CLASSROOM");
  const [editPriority, setEditPriority] = useState<number>(3);
  const [editReason, setEditReason] = useState<string>("");
  const [savingClass, setSavingClass] = useState(false);

  // Admin lifecycle moderation reason (reject / reassign / reopen)
  const [modReason, setModReason] = useState("");
  const [savingMod, setSavingMod] = useState(false);

  // Technicians management state
  const [technicians, setTechnicians] = useState<TechnicianProfile[]>([]);
  const [totalTechs, setTotalTechs] = useState(0);
  const [loadingTechs, setLoadingTechs] = useState(false);
  const [newTechName, setNewTechName] = useState("");
  const [newTechSpec, setNewTechSpec] = useState<LocationCategory>("CLASSROOM");
  const [creatingTech, setCreatingTech] = useState(false);

  // Alerts
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [successMsg, setSuccessMsg] = useState<string | null>(null);

  const loadReports = useCallback(
    async (
      pageNum: number,
      stVal: string,
      catVal: string,
      prioVal: string,
      qVal: string
    ) => {
      setLoadingReports(true);
      try {
        const res = await api.listAdminReports({
          page: pageNum,
          page_size: 20,
          status: stVal || undefined,
          category: catVal || undefined,
          priority: prioVal ? Number(prioVal) : undefined,
          q: qVal.trim() || undefined,
        });
        setReports(res.data || []);
        setTotalReports(res.meta?.total || 0);
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          router.replace("/login");
          return;
        }
        setErrorMsg(err instanceof Error ? err.message : "Gagal memuat laporan admin.");
      } finally {
        setLoadingReports(false);
      }
    },
    [router]
  );

  const loadTechnicians = useCallback(async () => {
    setLoadingTechs(true);
    try {
      const res = await api.listTechnicians({ page: 1, page_size: 50 });
      setTechnicians(res.data || []);
      setTotalTechs(res.meta?.total || 0);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Gagal memuat daftar teknisi.");
    } finally {
      setLoadingTechs(false);
    }
  }, []);

  const loadReportDetail = useCallback(async (reportId: string) => {
    setLoadingDetail(true);
    try {
      const [rep, hist, changes] = await Promise.all([
        api.getReport(reportId),
        api.getReportHistory(reportId),
        api.getClassificationChanges(reportId),
      ]);
      setSelectedReport(rep);
      setHistory(hist || []);
      setClassChanges(changes || []);
      setEditCategory(rep.location_category || "CLASSROOM");
      setEditPriority(rep.priority_score || 3);
      setEditReason("");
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
        if (u.role === "REPORTER") {
          router.replace("/reporter");
          return;
        }
        if (u.role !== "ADMIN") {
          await api.logout().catch(() => null);
          router.replace("/login");
          return;
        }
        setUser(u);
        setAuthChecking(false);
        void loadReports(1, "", "", "", "");
        void loadTechnicians();
      })
      .catch(() => {
        if (active) router.replace("/login");
      });
    return () => {
      active = false;
    };
  }, [router, loadReports, loadTechnicians]);

  const summaryCounts = useMemo(() => {
    const counts = {
      total: totalReports,
      needsReview: 0,
      dispatched: 0,
      inProgress: 0,
      completed: 0,
      slaBreached: 0,
    };
    for (const r of reports) {
      if (r.status === "NEEDS_REVIEW") counts.needsReview++;
      if (r.status === "DISPATCHED") counts.dispatched++;
      if (r.status === "ASSIGNED" || r.status === "IN_PROGRESS") counts.inProgress++;
      if (r.status === "COMPLETED") counts.completed++;
      if (r.review_breached || r.response_breached || r.resolution_breached) {
        counts.slaBreached++;
      }
    }
    return counts;
  }, [reports, totalReports]);

  const handleSaveClassification = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedReport) return;
    setErrorMsg(null);
    setSuccessMsg(null);

    if (editReason.trim().length < 3) {
      setErrorMsg("Alasan penetapan/koreksi klasifikasi wajib diisi minimal 3 karakter.");
      return;
    }

    setSavingClass(true);
    try {
      const updated = await api.adminSetClassification(selectedReport.id, {
        location_category: editCategory,
        priority_score: editPriority,
        reason: editReason.trim(),
      });
      setSuccessMsg(
        `Klasifikasi laporan ${updated.ticket_code} berhasil disimpan (${formatCategoryLabel(updated.location_category)}, prioritas ${updated.priority_score}) dan tercatat di riwayat audit.`
      );
      await loadReportDetail(updated.id);
      await loadReports(page, statusFilter, categoryFilter, priorityFilter, searchQuery);
    } catch (err) {
      if (err instanceof ApiError) {
        setErrorMsg(err.message);
      } else {
        setErrorMsg("Gagal menyimpan perubahan klasifikasi.");
      }
    } finally {
      setSavingClass(false);
    }
  };

  const handleModAction = async (action: "reject" | "reassign" | "reopen") => {
    if (!selectedReport) return;
    setErrorMsg(null);
    setSuccessMsg(null);

    if ((action === "reject" || action === "reopen") && modReason.trim().length < 3) {
      setErrorMsg("Alasan wajib diisi minimal 3 karakter untuk menolak atau membuka kembali laporan.");
      return;
    }

    setSavingMod(true);
    try {
      let updated: ReportItem;
      if (action === "reject") {
        updated = await api.adminRejectReport(selectedReport.id, modReason.trim());
      } else if (action === "reassign") {
        updated = await api.adminReassignReport(
          selectedReport.id,
          modReason.trim() || "Reassigned oleh Admin"
        );
      } else {
        updated = await api.adminReopenReport(selectedReport.id, modReason.trim());
      }
      setModReason("");
      setSuccessMsg(`Status laporan ${updated.ticket_code} berhasil diperbarui menjadi "${formatStatusLabel(updated.status)}".`);
      await loadReportDetail(updated.id);
      await loadReports(page, statusFilter, categoryFilter, priorityFilter, searchQuery);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Gagal menjalankan aksi laporan.");
    } finally {
      setSavingMod(false);
    }
  };

  const handleCreateTechnician = async (e: React.FormEvent) => {
    e.preventDefault();
    setErrorMsg(null);
    setSuccessMsg(null);
    setCreatingTech(true);
    try {
      const created = await api.createTechnician({
        full_name: newTechName.trim(),
        specialization: newTechSpec,
      });
      setSuccessMsg(
        `Teknisi ${created.full_name} (${formatCategoryLabel(created.specialization)}) berhasil ditambahkan.`
      );
      setNewTechName("");
      await loadTechnicians();
    } catch (err) {
      if (err instanceof ApiError) {
        setErrorMsg(err.message);
      } else {
        setErrorMsg("Gagal menambahkan teknisi.");
      }
    } finally {
      setCreatingTech(false);
    }
  };

  const handleToggleTechActive = async (tech: TechnicianProfile) => {
    setErrorMsg(null);
    setSuccessMsg(null);
    try {
      const updated = await api.setTechnicianStatus(tech.id, !tech.is_active);
      setSuccessMsg(
        `Status teknisi ${updated.full_name} diubah menjadi ${
          updated.is_active ? "Aktif" : "Nonaktif"
        }.`
      );
      await loadTechnicians();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Gagal mengubah status teknisi.");
    }
  };

  const handleChangeTechSpecialization = async (
    tech: TechnicianProfile,
    nextSpec: LocationCategory
  ) => {
    setErrorMsg(null);
    setSuccessMsg(null);
    try {
      const updated = await api.updateTechnician(tech.id, {
        specialization: nextSpec,
      });
      setSuccessMsg(
        `Spesialisasi teknisi ${updated.full_name} diubah menjadi ${formatCategoryLabel(updated.specialization)}.`
      );
      await loadTechnicians();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Gagal mengubah spesialisasi teknisi.");
    }
  };

  if (authChecking || !user) {
    return (
      <main className="flex min-h-screen items-center justify-center bg-slate-50 p-6">
        <div className="rounded-xl border border-slate-200 bg-white px-6 py-4 text-sm text-slate-600 shadow-sm">
          Memuat Dashboard Admin...
        </div>
      </main>
    );
  }

  return (
    <div className="min-h-screen bg-slate-50">
      <TopNavbar user={user} activeRole="ADMIN" />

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

        {successMsg && (
          <div
            role="status"
            className="mb-6 flex items-center justify-between rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-3 text-xs font-medium text-emerald-900"
          >
            <span>{successMsg}</span>
            <button
              type="button"
              onClick={() => setSuccessMsg(null)}
              className="ml-4 font-bold text-emerald-900"
            >
              ✕
            </button>
          </div>
        )}

        {/* Summary Cards */}
        <section className="mb-6 grid grid-cols-2 gap-4 sm:grid-cols-3 lg:grid-cols-6">
          <div className="rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
            <div className="text-xs font-semibold uppercase text-slate-500">Total Laporan</div>
            <div className="mt-1 text-2xl font-bold text-slate-900">{summaryCounts.total}</div>
          </div>
          <div
            onClick={() => {
              setActiveSection("reports");
              setStatusFilter("NEEDS_REVIEW");
              void loadReports(1, "NEEDS_REVIEW", categoryFilter, priorityFilter, searchQuery);
            }}
            className="cursor-pointer rounded-2xl border border-amber-300 bg-amber-50/70 p-4 shadow-sm hover:bg-amber-100/70"
          >
            <div className="text-xs font-semibold uppercase text-amber-900">
              Perlu Ditinjau
            </div>
            <div className="mt-1 text-2xl font-bold text-amber-900">
              {summaryCounts.needsReview}
            </div>
          </div>
          <div className="rounded-2xl border border-blue-200 bg-white p-4 shadow-sm">
            <div className="text-xs font-semibold uppercase text-blue-800">Menunggu Teknisi</div>
            <div className="mt-1 text-2xl font-bold text-blue-900">
              {summaryCounts.dispatched}
            </div>
          </div>
          <div className="rounded-2xl border border-purple-200 bg-white p-4 shadow-sm">
            <div className="text-xs font-semibold uppercase text-purple-800">
              Sedang Dikerjakan
            </div>
            <div className="mt-1 text-2xl font-bold text-purple-900">
              {summaryCounts.inProgress}
            </div>
          </div>
          <div className="rounded-2xl border border-emerald-200 bg-white p-4 shadow-sm">
            <div className="text-xs font-semibold uppercase text-emerald-800">Selesai</div>
            <div className="mt-1 text-2xl font-bold text-emerald-900">
              {summaryCounts.completed}
            </div>
          </div>
          <div className="rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
            <div className="text-xs font-semibold uppercase text-slate-500">Total Teknisi</div>
            <div className="mt-1 text-2xl font-bold text-slate-900">{totalTechs}</div>
          </div>
        </section>

        {/* Navigation Tabs */}
        <div className="mb-6 flex flex-wrap items-center gap-2">
          <button
            type="button"
            onClick={() => setActiveSection("reports")}
            className={`rounded-xl px-4 py-2 text-xs font-bold ${
              activeSection === "reports"
                ? "bg-slate-900 text-white"
                : "border border-slate-300 bg-white text-slate-700 hover:bg-slate-100"
            }`}
          >
            Kelola Laporan ({totalReports})
          </button>
          <button
            type="button"
            onClick={() => {
              setActiveSection("reports");
              setStatusFilter("NEEDS_REVIEW");
              void loadReports(1, "NEEDS_REVIEW", categoryFilter, priorityFilter, searchQuery);
            }}
            className={`rounded-xl px-4 py-2 text-xs font-bold ${
              activeSection === "reports" && statusFilter === "NEEDS_REVIEW"
                ? "bg-amber-600 text-white"
                : "border border-amber-300 bg-amber-50 text-amber-900 hover:bg-amber-100"
            }`}
          >
            Perlu Ditinjau
          </button>
          <button
            type="button"
            onClick={() => setActiveSection("technicians")}
            className={`rounded-xl px-4 py-2 text-xs font-bold ${
              activeSection === "technicians"
                ? "bg-slate-900 text-white"
                : "border border-slate-300 bg-white text-slate-700 hover:bg-slate-100"
            }`}
          >
            Kelola Teknisi ({totalTechs})
          </button>
        </div>

        {activeSection === "technicians" ? (
          <div className="grid gap-8 lg:grid-cols-12">
            {/* Create Technician Form */}
            <section className="lg:col-span-5">
              <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
                <h2 className="text-base font-bold text-slate-900">
                  Tambah Teknisi Baru
                </h2>
                <p className="mt-1 text-xs text-slate-500">
                  Daftarkan profil teknisi beserta spesialisasinya. Teknisi berinteraksi dengan sistem
                  melalui Telegram Bot sesuai spesialisasi masing-masing.
                </p>

                <form onSubmit={(e) => void handleCreateTechnician(e)} className="mt-4 space-y-4">
                  <div>
                    <label className="block text-xs font-semibold uppercase text-slate-700">
                      Nama Lengkap Teknisi *
                    </label>
                    <input
                      type="text"
                      required
                      value={newTechName}
                      onChange={(e) => setNewTechName(e.target.value)}
                      placeholder="Contoh: Hendra Wijaya"
                      className="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-sm text-slate-900"
                    />
                  </div>

                  <div>
                    <label className="block text-xs font-semibold uppercase text-slate-700">
                      Spesialisasi *
                    </label>
                    <select
                      value={newTechSpec}
                      onChange={(e) => setNewTechSpec(e.target.value as LocationCategory)}
                      className="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-sm text-slate-900"
                    >
                      <option value="CLASSROOM">Fasilitas Ruang Kelas</option>
                      <option value="PUBLIC_INFRASTRUCTURE">Infrastruktur Umum</option>
                    </select>
                  </div>

                  <button
                    type="submit"
                    disabled={creatingTech}
                    className="w-full rounded-xl bg-slate-900 px-4 py-2.5 text-sm font-semibold text-white hover:bg-slate-800 disabled:opacity-50"
                  >
                    {creatingTech ? "Menyimpan..." : "Simpan Teknisi"}
                  </button>
                </form>
              </div>
            </section>

            {/* Technician List */}
            <section className="lg:col-span-7">
              <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
                <div className="flex items-center justify-between border-b border-slate-200 pb-4">
                  <h2 className="text-base font-bold text-slate-900">
                    Daftar Teknisi Terdaftar ({totalTechs})
                  </h2>
                  <button
                    type="button"
                    onClick={() => void loadTechnicians()}
                    disabled={loadingTechs}
                    className="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-semibold text-slate-700 hover:bg-slate-100"
                  >
                    {loadingTechs ? "Memuat..." : "Segarkan"}
                  </button>
                </div>

                <div className="mt-4 space-y-3">
                  {technicians.length === 0 ? (
                    <div className="py-8 text-center text-sm text-slate-500">
                      Belum ada teknisi terdaftar.
                    </div>
                  ) : (
                    technicians.map((tech) => (
                      <div
                        key={tech.id}
                        className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-200 p-4"
                      >
                        <div>
                          <div className="flex items-center gap-2">
                            <span className="text-sm font-bold text-slate-900">
                              {tech.full_name}
                            </span>
                            <span
                              className={`rounded-full px-2 py-0.5 text-[11px] font-semibold ${
                                tech.is_active
                                  ? "bg-emerald-100 text-emerald-800"
                                  : "bg-red-100 text-red-800"
                              }`}
                            >
                              {tech.is_active ? "Aktif" : "Nonaktif"}
                            </span>
                          </div>
                          <div className="mt-0.5 text-xs text-slate-500">
                            Terhubung melalui Telegram Bot
                          </div>
                          <div className="mt-2">
                            <CategoryBadge category={tech.specialization} />
                          </div>
                        </div>

                        <div className="flex flex-wrap items-center gap-2">
                          <select
                            aria-label="Ubah Spesialisasi Teknisi"
                            value={tech.specialization}
                            onChange={(e) =>
                              void handleChangeTechSpecialization(
                                tech,
                                e.target.value as LocationCategory
                              )
                            }
                            className="rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs text-slate-800"
                          >
                            <option value="CLASSROOM">Fasilitas Ruang Kelas</option>
                            <option value="PUBLIC_INFRASTRUCTURE">Infrastruktur Umum</option>
                          </select>
                          <button
                            type="button"
                            onClick={() => void handleToggleTechActive(tech)}
                            className={`rounded-lg border px-3 py-1.5 text-xs font-semibold ${
                              tech.is_active
                                ? "border-red-300 bg-red-50 text-red-800 hover:bg-red-100"
                                : "border-emerald-300 bg-emerald-50 text-emerald-800 hover:bg-emerald-100"
                            }`}
                          >
                            {tech.is_active ? "Nonaktifkan" : "Aktifkan"}
                          </button>
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </div>
            </section>
          </div>
        ) : (
          <div className="grid gap-8 lg:grid-cols-12">
            {/* Left Column: Reports Filter & Table/List */}
            <section className="lg:col-span-6">
              <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 pb-4">
                  <h2 className="text-base font-bold text-slate-900">
                    Daftar Seluruh Laporan ({totalReports})
                  </h2>
                  <button
                    type="button"
                    onClick={() =>
                      void loadReports(
                        page,
                        statusFilter,
                        categoryFilter,
                        priorityFilter,
                        searchQuery
                      )
                    }
                    disabled={loadingReports}
                    className="rounded-lg border border-slate-300 px-3 py-1.5 text-xs font-semibold text-slate-700 hover:bg-slate-100"
                  >
                    {loadingReports ? "Memuat..." : "Segarkan"}
                  </button>
                </div>

                {/* Filter Controls */}
                <div className="mt-4 grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <input
                    type="text"
                    value={searchQuery}
                    onChange={(e) => {
                      const val = e.target.value;
                      setSearchQuery(val);
                      setPage(1);
                      void loadReports(1, statusFilter, categoryFilter, priorityFilter, val);
                    }}
                    placeholder="Cari deskripsi / lokasi / ringkasan..."
                    className="rounded-lg border border-slate-300 px-3 py-1.5 text-xs text-slate-900 sm:col-span-2"
                  />
                  <select
                    aria-label="Filter Status"
                    value={statusFilter}
                    onChange={(e) => {
                      const val = e.target.value;
                      setStatusFilter(val);
                      setPage(1);
                      void loadReports(1, val, categoryFilter, priorityFilter, searchQuery);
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

                  <select
                    aria-label="Filter Kategori"
                    value={categoryFilter}
                    onChange={(e) => {
                      const val = e.target.value;
                      setCategoryFilter(val);
                      setPage(1);
                      void loadReports(1, statusFilter, val, priorityFilter, searchQuery);
                    }}
                    className="rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs text-slate-800"
                  >
                    <option value="">Semua Kategori</option>
                    <option value="CLASSROOM">Fasilitas Ruang Kelas</option>
                    <option value="PUBLIC_INFRASTRUCTURE">Infrastruktur Umum</option>
                  </select>

                  <select
                    aria-label="Filter Prioritas"
                    value={priorityFilter}
                    onChange={(e) => {
                      const val = e.target.value;
                      setPriorityFilter(val);
                      setPage(1);
                      void loadReports(1, statusFilter, categoryFilter, val, searchQuery);
                    }}
                    className="rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-xs text-slate-800 sm:col-span-2"
                  >
                    <option value="">Semua Prioritas</option>
                    <option value="5">Kritis</option>
                    <option value="4">Tinggi</option>
                    <option value="3">Sedang</option>
                    <option value="2">Rendah</option>
                    <option value="1">Sangat Rendah</option>
                  </select>
                </div>

                {/* Reports List */}
                <div className="mt-4 space-y-3">
                  {reports.length === 0 ? (
                    <div className="rounded-xl border border-dashed border-slate-300 py-10 text-center text-sm text-slate-500">
                      Tidak ada laporan yang cocok dengan filter saat ini.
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
                            <AIStatusBadge status={rep.ai_status} />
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
                          {rep.assignee && (
                            <span className="rounded bg-indigo-50 px-2 py-0.5 text-xs font-medium text-indigo-800">
                              🛠️ {rep.assignee.full_name}
                            </span>
                          )}
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </div>
            </section>

            {/* Right Column: Report Detail, Manual/Override Classification Form, & Audit Trail */}
            <section className="lg:col-span-6">
              {!selectedReport ? (
                <div className="rounded-2xl border border-dashed border-slate-300 bg-white p-12 text-center text-sm text-slate-500">
                  Pilih salah satu laporan di sebelah kiri untuk melihat detail, foto, lokasi,
                  mengoreksi klasifikasi, atau memeriksa riwayat perubahan.
                </div>
              ) : (
                <div className="space-y-6">
                  <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
                    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 pb-4">
                      <div>
                        <div className="flex items-center gap-2">
                          <h2 className="text-base font-bold text-slate-900">
                            Detail Laporan {selectedReport.ticket_code}
                          </h2>
                          <StatusBadge status={selectedReport.status} />
                          <AIStatusBadge status={selectedReport.ai_status} />
                        </div>
                        <p className="mt-0.5 text-xs text-slate-500">
                          Dibuat: {formatJakartaDate(selectedReport.created_at)}
                        </p>
                      </div>
                      <button
                        type="button"
                        onClick={() => void loadReportDetail(selectedReport.id)}
                        disabled={loadingDetail}
                        className="rounded-lg border border-slate-300 px-3 py-1 text-xs font-semibold text-slate-700 hover:bg-slate-100"
                      >
                        {loadingDetail ? "Memuat..." : "Segarkan Detail"}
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
                            Klasifikasi Aktif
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
                          {selectedReport.priority_reason && (
                            <p className="mt-1 text-xs text-slate-600">
                              <strong>Alasan Prioritas:</strong> {selectedReport.priority_reason}
                            </p>
                          )}
                        </div>

                        <div>
                          <div className="text-xs font-semibold uppercase text-slate-500">
                            Lokasi & SLA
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
                              Lihat di Google Maps ↗
                            </a>
                          ) : (
                            <p className="mt-1 text-xs text-slate-500">
                              Koordinat GPS tidak tersedia (menggunakan catatan lokasi manual)
                            </p>
                          )}
                          <div className="mt-2 text-xs text-slate-700">
                            <strong>Batas Respons:</strong>{" "}
                            {formatJakartaDate(selectedReport.sla.response_due_at)}
                          </div>
                          <div className="text-xs text-slate-700">
                            <strong>Batas Penyelesaian:</strong>{" "}
                            {formatJakartaDate(selectedReport.sla.resolution_due_at)}
                          </div>
                        </div>
                      </div>

                      {/* Attachments */}
                      <div>
                        <div className="text-xs font-semibold uppercase text-slate-500">
                          Foto Lampiran ({selectedReport.attachments?.length || 0})
                        </div>
                        {!selectedReport.attachments ||
                        selectedReport.attachments.length === 0 ? (
                          <p className="mt-1 text-xs text-slate-500">Belum ada foto lampiran.</p>
                        ) : (
                          <div className="mt-2 grid grid-cols-2 gap-3 sm:grid-cols-3">
                            {selectedReport.attachments.map((att) => (
                              <a
                                key={att.id}
                                href={att.url}
                                target="_blank"
                                rel="noreferrer"
                                className="overflow-hidden rounded-xl border border-slate-200 bg-slate-100"
                              >
                                {/* eslint-disable-next-line @next/next/no-img-element */}
                                <img
                                  src={att.url}
                                  alt={att.original_filename || att.kind}
                                  className="h-24 w-full object-cover"
                                />
                                <div className="flex items-center justify-between bg-white px-2 py-1 text-[10px]">
                                  <span className="font-bold text-slate-800">{formatAttachmentKindLabel(att.kind)}</span>
                                  <span className="text-slate-500">
                                    {Math.round(att.size_bytes / 1024)} KB
                                  </span>
                                </div>
                              </a>
                            ))}
                          </div>
                        )}
                      </div>
                    </div>
                  </div>

                  {/* Manual Classification / AI Override Form ([D-25]) */}
                  {selectedReport.status !== "COMPLETED" &&
                    selectedReport.status !== "REJECTED" && (
                      <div className="rounded-2xl border border-indigo-200 bg-white p-6 shadow-sm">
                        <h3 className="text-sm font-bold text-slate-900">
                          Ubah Kategori & Prioritas
                        </h3>
                        <p className="mt-1 text-xs text-slate-500">
                          Setiap perubahan wajib disertai alasan dan akan tercatat di riwayat audit.
                        </p>

                        <form
                          onSubmit={(e) => void handleSaveClassification(e)}
                          className="mt-4 space-y-3"
                        >
                          <div className="grid gap-3 sm:grid-cols-2">
                            <div>
                              <label className="block text-xs font-semibold uppercase text-slate-700">
                                Kategori *
                              </label>
                              <select
                                value={editCategory}
                                onChange={(e) =>
                                  setEditCategory(e.target.value as LocationCategory)
                                }
                                className="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-xs text-slate-900"
                              >
                                <option value="CLASSROOM">Fasilitas Ruang Kelas</option>
                                <option value="PUBLIC_INFRASTRUCTURE">Infrastruktur Umum</option>
                              </select>
                            </div>

                            <div>
                              <label className="block text-xs font-semibold uppercase text-slate-700">
                                Prioritas *
                              </label>
                              <select
                                value={editPriority}
                                onChange={(e) => setEditPriority(Number(e.target.value))}
                                className="mt-1 block w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-xs text-slate-900"
                              >
                                <option value={5}>5 — Kritis (Respons &lt; 15m)</option>
                                <option value={4}>4 — Tinggi (Respons &lt; 1h)</option>
                                <option value={3}>3 — Sedang (Respons &lt; 4h)</option>
                                <option value={2}>2 — Rendah (Respons &lt; 12h)</option>
                                <option value={1}>1 — Sangat Rendah (Respons &lt; 12h)</option>
                              </select>
                            </div>
                          </div>

                          <div>
                            <label className="block text-xs font-semibold uppercase text-slate-700">
                              Alasan Perubahan *
                            </label>
                            <textarea
                              required
                              minLength={3}
                              maxLength={500}
                              rows={2}
                              value={editReason}
                              onChange={(e) => setEditReason(e.target.value)}
                              placeholder="Contoh: Kabel terkelupas di koridor utama membahayakan mahasiswa, prioritas dinaikkan menjadi Kritis..."
                              className="mt-1 block w-full rounded-lg border border-slate-300 px-3 py-2 text-xs text-slate-900"
                            />
                          </div>

                          <button
                            type="submit"
                            disabled={savingClass}
                            className="w-full rounded-xl bg-indigo-700 px-4 py-2 text-xs font-bold text-white hover:bg-indigo-800 disabled:opacity-50"
                          >
                            {savingClass
                              ? "Menyimpan..."
                              : "Simpan Klasifikasi"}
                          </button>
                        </form>
                      </div>
                    )}

                  {/* Admin Moderation Actions (Reject / Reassign / Reopen) */}
                  <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
                    <h3 className="text-sm font-bold text-slate-900">
                      Tindakan Laporan
                    </h3>
                    <div className="mt-3 space-y-3">
                      <input
                        type="text"
                        value={modReason}
                        onChange={(e) => setModReason(e.target.value)}
                        placeholder="Alasan tindakan (minimal 3 karakter)..."
                        className="block w-full rounded-lg border border-slate-300 px-3 py-2 text-xs text-slate-900"
                      />
                      <div className="flex flex-wrap gap-2">
                        {(selectedReport.status === "SUBMITTED" ||
                          selectedReport.status === "NEEDS_REVIEW" ||
                          selectedReport.status === "DISPATCHED") && (
                          <button
                            type="button"
                            disabled={savingMod}
                            onClick={() => void handleModAction("reject")}
                            className="rounded-lg border border-red-300 bg-red-50 px-3 py-1.5 text-xs font-bold text-red-800 hover:bg-red-100"
                          >
                            Tolak Laporan
                          </button>
                        )}
                        {(selectedReport.status === "ASSIGNED" ||
                          selectedReport.status === "IN_PROGRESS") && (
                          <button
                            type="button"
                            disabled={savingMod}
                            onClick={() => void handleModAction("reassign")}
                            className="rounded-lg border border-amber-300 bg-amber-50 px-3 py-1.5 text-xs font-bold text-amber-900 hover:bg-amber-100"
                          >
                            Lepas Penugasan Teknisi
                          </button>
                        )}
                        {selectedReport.status === "COMPLETED" && (
                          <button
                            type="button"
                            disabled={savingMod}
                            onClick={() => void handleModAction("reopen")}
                            className="rounded-lg border border-blue-300 bg-blue-50 px-3 py-1.5 text-xs font-bold text-blue-900 hover:bg-blue-100"
                          >
                            Buka Kembali Laporan
                          </button>
                        )}
                      </div>
                    </div>
                  </div>

                  {/* Audit Trail of Classification Changes & Status History */}
                  <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
                    <h3 className="text-sm font-bold text-slate-900">
                      Riwayat Perubahan Klasifikasi ({classChanges.length})
                    </h3>
                    {classChanges.length === 0 ? (
                      <p className="mt-2 text-xs text-slate-500">
                        Belum ada koreksi klasifikasi manual pada laporan ini.
                      </p>
                    ) : (
                      <div className="mt-3 space-y-2.5">
                        {classChanges.map((c) => (
                          <div
                            key={c.id}
                            className="rounded-xl border border-slate-200 bg-slate-50 p-3 text-xs"
                          >
                            <div className="flex flex-wrap items-center justify-between gap-2 font-semibold text-slate-900">
                              <span>
                                {formatCategoryLabel(c.old_location_category)} (prioritas{" "}
                                {c.old_priority_score ?? "—"}) → {formatCategoryLabel(c.new_location_category)}{" "}
                                (prioritas {c.new_priority_score})
                              </span>
                              <span className="text-slate-500">
                                {formatJakartaDate(c.created_at)}
                              </span>
                            </div>
                            <p className="mt-1 text-slate-700">
                              <strong>Alasan Admin:</strong> {c.reason}
                            </p>
                          </div>
                        ))}
                      </div>
                    )}

                    <h3 className="mt-6 text-sm font-bold text-slate-900">
                      Riwayat Status Laporan ({history.length})
                    </h3>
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
              )}
            </section>
          </div>
        )}
      </main>
    </div>
  );
}
