"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import {
  api,
  ApiError,
  AuthUser,
  ClassificationChangeEntry,
  IS_DEMO_MODE,
  isBackendUnavailableError,
  LocationCategory,
  ReportItem,
  SLASummary,
  StatusHistoryEntry,
  TechnicianLinkCodeIssue,
  TechnicianProfile,
  TelegramGroupItem,
  TelegramGroupPurpose,
} from "@/lib/api";
import { setDemoRole } from "@/lib/demo-data";
import { BackendOfflineCard } from "@/components/demo-banner";
import { TopNavbar } from "@/components/navbar";
import { CrimsonArcsBackdrop } from "@/components/campus-visuals";
import {
  AIStatusBadge,
  CategoryBadge,
  formatActorLabel,
  formatAttachmentKindLabel,
  formatCategoryLabel,
  formatFileSize,
  formatJakartaDate,
  formatStatusLabel,
  isVideoMimeType,
  PriorityBadge,
  StatusBadge,
} from "@/components/badges";

function categoryThumbnail(cat?: LocationCategory | null): string {
  return cat === "PUBLIC_INFRASTRUCTURE"
    ? "/images/category-infrastructure.webp"
    : "/images/category-classroom.webp";
}

export default function AdminDashboardPage() {
  const router = useRouter();
  const [user, setUser] = useState<AuthUser | null>(null);
  const [authChecking, setAuthChecking] = useState(true);
  const [backendOfflineMsg, setBackendOfflineMsg] = useState<string | null>(null);
  const [activeSection, setActiveSection] = useState<"reports" | "technicians">("reports");
  const demoSuffix = IS_DEMO_MODE
    ? " (Simulasi visual sementara - tidak tersimpan ke server)"
    : "";

  // Reports state & filters
  const [reports, setReports] = useState<ReportItem[]>([]);
  const [totalReports, setTotalReports] = useState(0);
  const [page, setPage] = useState(1);
  const [statusFilter, setStatusFilter] = useState("");
  const [categoryFilter, setCategoryFilter] = useState("");
  const [priorityFilter, setPriorityFilter] = useState("");
  const [searchQuery, setSearchQuery] = useState("");
  const [slaBreachedOnly, setSlaBreachedOnly] = useState(false);
  const [slaSummary, setSlaSummary] = useState<SLASummary | null>(null);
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
  const [confirmDeleteTechId, setConfirmDeleteTechId] = useState<string | null>(null);
  const [deletingTechId, setDeletingTechId] = useState<string | null>(null);
  const [issuingLinkFor, setIssuingLinkFor] = useState<string | null>(null);
  const [issuedLinkCode, setIssuedLinkCode] = useState<{
    techName: string;
    issue: TechnicianLinkCodeIssue;
  } | null>(null);
  const [copiedCommand, setCopiedCommand] = useState(false);

  // Telegram groups management state
  const [tgGroups, setTgGroups] = useState<TelegramGroupItem[]>([]);
  const [loadingGroups, setLoadingGroups] = useState(false);
  const [groupChatIDInput, setGroupChatIDInput] = useState("");
  const [groupTitleInput, setGroupTitleInput] = useState("");
  const [groupPurposeInput, setGroupPurposeInput] =
    useState<TelegramGroupPurpose>("TECHNICIAN_GROUP");
  const [groupSpecInput, setGroupSpecInput] = useState<LocationCategory>("CLASSROOM");
  const [savingGroup, setSavingGroup] = useState(false);

  // Alerts
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [successMsg, setSuccessMsg] = useState<string | null>(null);

  const loadSLASummary = useCallback(async () => {
    try {
      const summary = await api.getAdminSLASummary();
      setSlaSummary(summary);
    } catch {
      // Summary strip is non-blocking; main report list error handling covers auth expiry.
    }
  }, []);

  const loadReports = useCallback(
    async (
      pageNum: number,
      stVal: string,
      catVal: string,
      prioVal: string,
      qVal: string,
      slaBreachedVal: boolean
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
          sla_breached: slaBreachedVal ? true : undefined,
        });
        setReports(res.data || []);
        setTotalReports(res.meta?.total || 0);
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          router.replace("/login");
          return;
        }
        setErrorMsg(
          err instanceof Error ? err.message : "Gagal memuat laporan. Silakan segarkan halaman."
        );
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

  const loadTelegramGroups = useCallback(async () => {
    setLoadingGroups(true);
    try {
      const list = await api.listTelegramGroups();
      setTgGroups(list);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Gagal memuat konfigurasi grup Telegram.");
    } finally {
      setLoadingGroups(false);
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

  const checkSession = useCallback(async () => {
    setAuthChecking(true);
    setBackendOfflineMsg(null);
    if (IS_DEMO_MODE) {
      setDemoRole("ADMIN");
    }
    try {
      const u = await api.getMe();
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
      void loadReports(1, "", "", "", "", false);
      void loadSLASummary();
      void loadTechnicians();
      void loadTelegramGroups();
    } catch (err) {
      if (!IS_DEMO_MODE && isBackendUnavailableError(err)) {
        setBackendOfflineMsg(
          err instanceof Error
            ? err.message
            : "Server backend sedang tidak aktif. Jalankan backend lokal untuk membuka Dashboard Admin."
        );
        setAuthChecking(false);
        return;
      }
      router.replace("/login");
    }
  }, [router, loadReports, loadSLASummary, loadTechnicians, loadTelegramGroups]);

  useEffect(() => {
    void checkSession();
  }, [checkSession]);

  useEffect(() => {
    if (!issuedLinkCode && !confirmDeleteTechId) return;
    const onKeyDown = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") {
        setIssuedLinkCode(null);
        setConfirmDeleteTechId(null);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [issuedLinkCode, confirmDeleteTechId]);

  const summaryCounts = useMemo(() => {
    const counts = {
      needsReview: 0,
      dispatched: 0,
      inProgress: 0,
      completed: 0,
    };
    for (const r of reports) {
      if (r.status === "NEEDS_REVIEW") counts.needsReview++;
      if (r.status === "DISPATCHED") counts.dispatched++;
      if (r.status === "ASSIGNED" || r.status === "IN_PROGRESS") counts.inProgress++;
      if (r.status === "COMPLETED") counts.completed++;
    }
    return counts;
  }, [reports]);

  const applyQuickStatusFilter = (nextStatus: string) => {
    setActiveSection("reports");
    setStatusFilter(nextStatus);
    setSlaBreachedOnly(false);
    setPage(1);
    void loadReports(1, nextStatus, categoryFilter, priorityFilter, searchQuery, false);
  };

  const applyQuickSLABreachFilter = () => {
    const nextBreached = !slaBreachedOnly;
    setActiveSection("reports");
    setStatusFilter("");
    setSlaBreachedOnly(nextBreached);
    setPage(1);
    void loadReports(1, "", categoryFilter, priorityFilter, searchQuery, nextBreached);
  };

  const handleSaveClassification = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedReport) return;
    setErrorMsg(null);
    setSuccessMsg(null);

    if (editReason.trim().length < 3) {
      setErrorMsg("Alasan perubahan klasifikasi minimal 3 karakter.");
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
        `Klasifikasi ${updated.ticket_code} disimpan (${formatCategoryLabel(updated.location_category)}, prioritas ${updated.priority_score}).${demoSuffix}`
      );
      await loadReportDetail(updated.id);
      await loadReports(page, statusFilter, categoryFilter, priorityFilter, searchQuery, slaBreachedOnly);
      void loadSLASummary();
    } catch (err) {
      if (err instanceof ApiError) {
        setErrorMsg(err.message);
      } else {
        setErrorMsg("Gagal menyimpan klasifikasi.");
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
      setErrorMsg("Isi alasan minimal 3 karakter sebelum menolak atau membuka ulang laporan.");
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
          modReason.trim() || "Penugasan dilepas oleh Admin"
        );
      } else {
        updated = await api.adminReopenReport(selectedReport.id, modReason.trim());
      }
      setModReason("");
      setSuccessMsg(
        `Status ${updated.ticket_code} diperbarui menjadi ${formatStatusLabel(updated.status)}.${demoSuffix}`
      );
      await loadReportDetail(updated.id);
      await loadReports(page, statusFilter, categoryFilter, priorityFilter, searchQuery, slaBreachedOnly);
      void loadSLASummary();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Gagal memperbarui status laporan.");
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
        `Teknisi ${created.full_name} (${formatCategoryLabel(created.specialization)}) berhasil ditambahkan.${demoSuffix}`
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
        }.${demoSuffix}`
      );
      await loadTechnicians();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Gagal mengubah status teknisi.");
    }
  };

  const handleDeleteTechnician = async (tech: TechnicianProfile) => {
    setErrorMsg(null);
    setSuccessMsg(null);
    setDeletingTechId(tech.id);
    try {
      await api.deleteTechnician(tech.id);
      if (issuedLinkCode?.issue.technician_id === tech.id) {
        setIssuedLinkCode(null);
      }
      setConfirmDeleteTechId(null);
      setSuccessMsg(`Teknisi ${tech.full_name} berhasil dihapus.${demoSuffix}`);
      await loadTechnicians();
    } catch (err) {
      setConfirmDeleteTechId(null);
      setErrorMsg(err instanceof Error ? err.message : "Gagal menghapus teknisi.");
    } finally {
      setDeletingTechId(null);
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
        `Spesialisasi ${updated.full_name} diubah menjadi ${formatCategoryLabel(updated.specialization)}.${demoSuffix}`
      );
      await loadTechnicians();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Gagal mengubah spesialisasi teknisi.");
    }
  };

  const handleGenerateLinkCode = async (tech: TechnicianProfile) => {
    setErrorMsg(null);
    setSuccessMsg(null);
    setCopiedCommand(false);
    setIssuingLinkFor(tech.id);
    try {
      const issue = await api.createTechnicianLinkCode(tech.id);
      setIssuedLinkCode({ techName: tech.full_name, issue });
      setSuccessMsg(
        `Kode aktivasi Telegram untuk ${tech.full_name} berhasil dibuat.${demoSuffix}`
      );
      await loadTechnicians();
    } catch (err) {
      setErrorMsg(
        err instanceof Error ? err.message : "Gagal membuat kode aktivasi Telegram teknisi."
      );
    } finally {
      setIssuingLinkFor(null);
    }
  };

  const handleCopyStartCommand = async (code: string) => {
    try {
      await navigator.clipboard.writeText(`/start ${code}`);
      setCopiedCommand(true);
    } catch {
      setErrorMsg("Browser tidak mengizinkan salin otomatis. Salin perintah secara manual.");
    }
  };

  const handleSaveTelegramGroup = async (e: React.FormEvent) => {
    e.preventDefault();
    setErrorMsg(null);
    setSuccessMsg(null);

    const parsedChatID = Number(groupChatIDInput.trim());
    if (!Number.isSafeInteger(parsedChatID) || parsedChatID === 0) {
      setErrorMsg("Chat ID grup Telegram harus berupa bilangan bulat valid (contoh: -1001234567890).");
      return;
    }

    setSavingGroup(true);
    try {
      const saved = await api.upsertTelegramGroup({
        chat_id: parsedChatID,
        title: groupTitleInput.trim(),
        purpose: groupPurposeInput,
        specialization: groupPurposeInput === "TECHNICIAN_GROUP" ? groupSpecInput : undefined,
        is_active: true,
      });
      setSuccessMsg(
        `Konfigurasi grup Telegram "${saved.title}" (${saved.chat_id}) disimpan.${demoSuffix}`
      );
      setGroupChatIDInput("");
      setGroupTitleInput("");
      await loadTelegramGroups();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Gagal menyimpan grup Telegram.");
    } finally {
      setSavingGroup(false);
    }
  };

  const handleToggleTelegramGroupActive = async (grp: TelegramGroupItem) => {
    setErrorMsg(null);
    setSuccessMsg(null);
    try {
      const updated = await api.updateTelegramGroup(grp.id, { is_active: !grp.is_active });
      setSuccessMsg(
        `Grup "${updated.title}" diubah menjadi ${updated.is_active ? "Aktif" : "Nonaktif"}.${demoSuffix}`
      );
      await loadTelegramGroups();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : "Gagal mengubah status grup Telegram.");
    }
  };

  if (backendOfflineMsg) {
    return (
      <BackendOfflineCard
        pageTitle="Dashboard Admin"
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
          Memuat Dashboard Admin...
        </div>
      </main>
    );
  }

  return (
    <div className="min-h-screen bg-canvas text-ink">
      <TopNavbar user={user} activeRole="ADMIN" />

      <main id="konten-utama" className="mx-auto max-w-7xl px-4 py-5 sm:px-6 sm:py-7">
        {/* Compact Crimson Triage Header + Actionable Filter Chips */}
        <section className="on-crimson relative mb-6 overflow-hidden rounded-3xl border border-crimson-dark bg-crimson-dark p-5 text-white shadow-sm sm:p-6">
          <CrimsonArcsBackdrop />

          <div className="relative flex flex-wrap items-center justify-between gap-4">
            <div>
              <h1 className="text-xl font-extrabold tracking-tight text-white sm:text-2xl">
                Panel Pengelolaan Laporan & Teknisi
              </h1>
              <p className="mt-0.5 text-xs text-canvas sm:text-sm">
                Tinjau laporan masuk, periksa foto atau video bukti, dan kelola spesialisasi teknisi.
              </p>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                onClick={() => setActiveSection("reports")}
                className={`min-h-[44px] rounded-xl px-4 py-2 text-xs font-extrabold transition-colors ${
                  activeSection === "reports"
                    ? "bg-canvas text-ink"
                    : "border border-canvas/70 bg-crimson-deep/70 text-white hover:bg-crimson-deep"
                }`}
              >
                Laporan ({totalReports})
              </button>
              <button
                type="button"
                onClick={() => setActiveSection("technicians")}
                className={`min-h-[44px] rounded-xl px-4 py-2 text-xs font-extrabold transition-colors ${
                  activeSection === "technicians"
                    ? "bg-canvas text-ink"
                    : "border border-canvas/70 bg-crimson-deep/70 text-white hover:bg-crimson-deep"
                }`}
              >
                Teknisi ({totalTechs})
              </button>
            </div>
          </div>

          {/* Interactive Status Filter Row (every chip triggers a real filter) */}
          <div className="relative mt-4 flex flex-wrap gap-2">
            {[
              { label: "Semua", status: "", count: slaSummary?.total_reports ?? totalReports },
              { label: "Perlu Ditinjau", status: "NEEDS_REVIEW", count: slaSummary?.needs_review_reports ?? summaryCounts.needsReview },
              { label: "Menunggu Teknisi", status: "DISPATCHED", count: summaryCounts.dispatched },
              { label: "Dikerjakan", status: "IN_PROGRESS", count: summaryCounts.inProgress },
              { label: "Selesai", status: "COMPLETED", count: slaSummary?.completed_reports ?? summaryCounts.completed },
            ].map((chip) => {
              const selected =
                activeSection === "reports" && !slaBreachedOnly && statusFilter === chip.status;
              return (
                <button
                  key={chip.label}
                  type="button"
                  onClick={() => applyQuickStatusFilter(chip.status)}
                  className={`inline-flex min-h-[40px] items-center gap-2 rounded-xl px-3.5 py-1.5 text-xs font-bold transition-colors ${
                    selected
                      ? "bg-ink text-white"
                      : "bg-white/95 text-ink hover:bg-cream"
                  }`}
                >
                  <span>{chip.label}</span>
                  <span
                    className={`rounded-md px-1.5 py-0.5 text-[11px] font-extrabold ${
                      selected ? "bg-crimson text-white" : "bg-stonewarm text-ink"
                    }`}
                  >
                    {chip.count}
                  </span>
                </button>
              );
            })}
            <button
              type="button"
              onClick={applyQuickSLABreachFilter}
              className={`inline-flex min-h-[40px] items-center gap-2 rounded-xl px-3.5 py-1.5 text-xs font-bold transition-colors ${
                activeSection === "reports" && slaBreachedOnly
                  ? "bg-ink text-white ring-2 ring-white/70"
                  : "bg-[#FEF2F2] text-crimson-dark hover:bg-blush"
              }`}
            >
              <span>SLA Terlewat</span>
              <span
                className={`rounded-md px-1.5 py-0.5 text-[11px] font-extrabold ${
                  activeSection === "reports" && slaBreachedOnly
                    ? "bg-crimson text-white"
                    : "bg-crimson text-white"
                }`}
              >
                {slaSummary?.active_breached_reports ?? 0}
              </span>
            </button>
          </div>

          {slaSummary && (
            <div className="relative mt-3 flex flex-wrap items-center gap-x-5 gap-y-1.5 border-t border-white/15 pt-3 text-xs text-canvas">
              <span>
                Kepatuhan SLA Respons:{" "}
                <strong className="text-white">
                  {slaSummary.response_compliance_pct !== null
                    ? `${slaSummary.response_compliance_pct}%`
                    : "-"}
                </strong>{" "}
                ({slaSummary.response_met} tepat / {slaSummary.response_breached} terlewat)
              </span>
              <span>
                Kepatuhan SLA Selesai:{" "}
                <strong className="text-white">
                  {slaSummary.resolution_compliance_pct !== null
                    ? `${slaSummary.resolution_compliance_pct}%`
                    : "-"}
                </strong>{" "}
                ({slaSummary.resolution_met} tepat / {slaSummary.resolution_breached} terlewat)
              </span>
              <span>
                Tinjauan Manual Terlewat:{" "}
                <strong className="text-white">{slaSummary.review_breached}</strong>
              </span>
            </div>
          )}
        </section>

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

        {successMsg && (
          <div
            role="status"
            className="mb-5 flex items-center justify-between gap-3 rounded-2xl border border-[#10B981] bg-[#D1FAE5] px-4 py-3 text-xs font-semibold text-[#065F46]"
          >
            <span>{successMsg}</span>
            <button
              type="button"
              aria-label="Tutup pesan berhasil"
              onClick={() => setSuccessMsg(null)}
              className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg font-bold text-[#065F46] hover:bg-black/5"
            >
              ✕
            </button>
          </div>
        )}

        {activeSection === "technicians" ? (
          <div className="space-y-7">
            {issuedLinkCode && (
              <section
                role="region"
                aria-label="Kode Aktivasi Telegram Teknisi"
                className="rounded-3xl border-2 border-crimson bg-blush/70 p-5 shadow-sm sm:p-6"
              >
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div>
                    <h2 className="text-base font-extrabold text-crimson-dark">
                      Kode Aktivasi Sekali Pakai: {issuedLinkCode.techName}
                    </h2>
                    <p className="mt-1 text-xs font-medium text-ink">
                      Kode ini hanya ditampilkan satu kali. Minta teknisi mengirim perintah berikut
                      melalui chat pribadi (DM) ke bot Telegram iLapor:
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={() => setIssuedLinkCode(null)}
                    className="min-h-[44px] rounded-xl border border-crimson bg-white px-3.5 py-2 text-xs font-bold text-crimson-dark hover:bg-blush"
                  >
                    Tutup (Esc)
                  </button>
                </div>

                <div className="mt-4 flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-fieldline bg-white px-4 py-3">
                  <code className="text-base font-extrabold tracking-wide text-ink">
                    /start {issuedLinkCode.issue.code}
                  </code>
                  <div className="flex flex-wrap items-center gap-2">
                    <button
                      type="button"
                      onClick={() => void handleCopyStartCommand(issuedLinkCode.issue.code)}
                      className="min-h-[44px] rounded-xl bg-ink px-4 py-2 text-xs font-extrabold text-white transition-colors hover:bg-crimson-dark"
                    >
                      {copiedCommand ? "Perintah Disalin" : "Salin Perintah"}
                    </button>
                  </div>
                </div>
                <p className="mt-2.5 text-xs font-semibold text-muted">
                  Berlaku hingga: {formatJakartaDate(issuedLinkCode.issue.expires_at)} WIB. Kode
                  otomatis hangus setelah dipakai sekali.
                </p>
                {IS_DEMO_MODE && (
                  <p className="mt-2 rounded-xl border border-[#D97706] bg-[#FEF3C7] px-3 py-2 text-xs font-semibold text-[#78350F]">
                    Simulasi UI saja: kode contoh ini tidak terdaftar di server dan tidak dapat
                    mengaktifkan bot Telegram sungguhan.
                  </p>
                )}
              </section>
            )}

            <div className="grid gap-7 lg:grid-cols-12">
            {/* Create Technician Form with Visual Specialization Cards */}
            <section className="lg:col-span-5">
              <div className="rounded-3xl border border-line bg-white p-5 shadow-sm sm:p-6">
                <h2 className="text-base font-extrabold text-ink">Tambah Teknisi</h2>
                <p className="mt-1 text-xs text-muted">
                  Teknisi menerima dan memperbarui tugas melalui Telegram Bot sesuai spesialisasi.
                </p>

                <form onSubmit={(e) => void handleCreateTechnician(e)} className="mt-4 space-y-4">
                  <div>
                    <label htmlFor="tech_full_name" className="block text-xs font-extrabold text-ink">
                      Nama Lengkap Teknisi *
                    </label>
                    <input
                      id="tech_full_name"
                      type="text"
                      required
                      value={newTechName}
                      onChange={(e) => setNewTechName(e.target.value)}
                      placeholder="Ketik nama lengkap teknisi"
                      className="mt-1.5 block min-h-[46px] w-full rounded-xl border border-fieldline bg-cream px-3.5 py-2.5 text-sm text-ink placeholder:text-muted focus:border-crimson focus:bg-white focus:outline-none"
                    />
                  </div>

                  <fieldset>
                    <legend className="text-xs font-extrabold text-ink">Spesialisasi *</legend>
                    <div className="mt-2 grid grid-cols-2 gap-2.5">
                      {(
                        [
                          {
                            value: "CLASSROOM" as const,
                            title: "Ruang Kelas",
                            img: "/images/category-classroom.webp",
                            alt: "Spesialisasi fasilitas ruang kelas",
                          },
                          {
                            value: "PUBLIC_INFRASTRUCTURE" as const,
                            title: "Infrastruktur",
                            img: "/images/category-infrastructure.webp",
                            alt: "Spesialisasi infrastruktur umum",
                          },
                        ] as const
                      ).map((opt) => {
                        const active = newTechSpec === opt.value;
                        return (
                          <button
                            key={opt.value}
                            type="button"
                            aria-pressed={active}
                            onClick={() => setNewTechSpec(opt.value)}
                            className={`flex flex-col overflow-hidden rounded-2xl border-2 p-2 text-left transition-colors ${
                              active
                                ? "border-crimson bg-blush/50"
                                : "border-line bg-cream/60 hover:border-fieldline"
                            }`}
                          >
                            {/* eslint-disable-next-line @next/next/no-img-element */}
                            <img
                              src={opt.img}
                              alt={opt.alt}
                              width={640}
                              height={478}
                              className="aspect-[16/9] w-full rounded-xl object-cover"
                            />
                            <div className="mt-2 flex items-center justify-between px-0.5">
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
                          </button>
                        );
                      })}
                    </div>
                  </fieldset>

                  <button
                    type="submit"
                    disabled={creatingTech}
                    className="min-h-[48px] w-full rounded-xl bg-crimson px-4 py-3 text-sm font-extrabold text-white transition-colors hover:bg-crimson-dark disabled:opacity-50"
                  >
                    {creatingTech ? "Menyimpan..." : "Simpan Teknisi"}
                  </button>
                </form>
              </div>
            </section>

            {/* Technician List */}
            <section className="lg:col-span-7">
              <div className="rounded-3xl border border-line bg-white p-5 shadow-sm sm:p-6">
                <div className="flex items-center justify-between border-b border-line pb-4">
                  <h2 className="text-base font-extrabold text-ink">
                    Daftar Teknisi ({totalTechs})
                  </h2>
                  <button
                    type="button"
                    onClick={() => void loadTechnicians()}
                    disabled={loadingTechs}
                    className="min-h-[44px] rounded-xl border border-fieldline bg-white px-3.5 py-2 text-xs font-bold text-ink hover:bg-stonewarm disabled:opacity-50"
                  >
                    {loadingTechs ? "Memuat..." : "Segarkan"}
                  </button>
                </div>

                <div className="mt-4 space-y-3">
                  {loadingTechs && technicians.length === 0 ? (
                    <div className="py-8 text-center text-sm font-medium text-muted">
                      Memuat daftar teknisi...
                    </div>
                  ) : technicians.length === 0 ? (
                    <div className="rounded-2xl border border-dashed border-fieldline px-4 py-8 text-center">
                      <p className="text-sm font-bold text-ink">Belum ada teknisi terdaftar</p>
                      <p className="mt-1 text-xs text-muted">
                        Tambahkan teknisi baru melalui formulir di samping.
                      </p>
                    </div>
                  ) : (
                    technicians.map((tech) => (
                      <div
                        key={tech.id}
                        className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-line bg-cream/40 p-4"
                      >
                        <div className="flex items-center gap-3">
                          {/* eslint-disable-next-line @next/next/no-img-element */}
                          <img
                            src={categoryThumbnail(tech.specialization)}
                            alt=""
                            width={120}
                            height={90}
                            loading="lazy"
                            className="h-14 w-14 shrink-0 rounded-xl border border-line object-cover"
                          />
                          <div>
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="text-sm font-extrabold text-ink">
                                {tech.full_name}
                              </span>
                              <span
                                className={`rounded-lg border px-2 py-0.5 text-[11px] font-bold ${
                                  tech.is_active
                                    ? "border-[#10B981] bg-[#D1FAE5] text-[#065F46]"
                                    : "border-crimson bg-blush text-crimson-dark"
                                }`}
                              >
                                {tech.is_active ? "Aktif" : "Nonaktif"}
                              </span>
                              <span
                                className={`rounded-lg border px-2 py-0.5 text-[11px] font-bold ${
                                  tech.telegram_user_id
                                    ? "border-[#0284C7] bg-[#E0F2FE] text-[#075985]"
                                    : "border-[#D97706] bg-[#FEF3C7] text-[#92400E]"
                                }`}
                              >
                                {tech.telegram_user_id
                                  ? tech.telegram_username
                                    ? `Telegram @${tech.telegram_username}`
                                    : "Telegram Terhubung"
                                  : "Belum Terhubung Telegram"}
                              </span>
                            </div>
                            <div className="mt-0.5 text-xs text-muted">
                              Status onboarding: {tech.onboarding_status}
                            </div>
                            <div className="mt-1.5">
                              <CategoryBadge category={tech.specialization} />
                            </div>
                          </div>
                        </div>

                        <div className="flex flex-wrap items-center gap-2">
                          <button
                            type="button"
                            disabled={!tech.is_active || issuingLinkFor === tech.id}
                            onClick={() => void handleGenerateLinkCode(tech)}
                            className="min-h-[44px] rounded-xl bg-crimson px-3.5 py-2 text-xs font-bold text-white transition-colors hover:bg-crimson-dark disabled:cursor-not-allowed disabled:opacity-50"
                          >
                            {issuingLinkFor === tech.id
                              ? "Membuat Kode..."
                              : tech.telegram_user_id
                              ? "Buat Kode Tautan Ulang"
                              : "Buat Kode Aktivasi"}
                          </button>
                          <select
                            aria-label={`Ubah spesialisasi ${tech.full_name}`}
                            value={tech.specialization}
                            onChange={(e) =>
                              void handleChangeTechSpecialization(
                                tech,
                                e.target.value as LocationCategory
                              )
                            }
                            className="min-h-[44px] rounded-xl border border-fieldline bg-white px-3 py-2 text-xs font-semibold text-ink"
                          >
                            <option value="CLASSROOM">Ruang Kelas</option>
                            <option value="PUBLIC_INFRASTRUCTURE">Infrastruktur Umum</option>
                          </select>
                          <button
                            type="button"
                            onClick={() => void handleToggleTechActive(tech)}
                            className={`min-h-[44px] rounded-xl border px-3.5 py-2 text-xs font-bold transition-colors ${
                              tech.is_active
                                ? "border-crimson bg-blush text-crimson-dark hover:bg-crimson hover:text-white"
                                : "border-[#10B981] bg-[#D1FAE5] text-[#065F46] hover:bg-[#A7F3D0]"
                            }`}
                          >
                            {tech.is_active ? "Nonaktifkan" : "Aktifkan"}
                          </button>
                          {confirmDeleteTechId === tech.id ? (
                            <div className="flex items-center gap-1.5">
                              <button
                                type="button"
                                disabled={deletingTechId === tech.id}
                                onClick={() => void handleDeleteTechnician(tech)}
                                className="min-h-[44px] rounded-xl bg-crimson px-3.5 py-2 text-xs font-extrabold text-white transition-colors hover:bg-crimson-dark disabled:opacity-50"
                              >
                                {deletingTechId === tech.id ? "Menghapus..." : "Yakin Hapus"}
                              </button>
                              <button
                                type="button"
                                disabled={deletingTechId === tech.id}
                                onClick={() => setConfirmDeleteTechId(null)}
                                className="min-h-[44px] rounded-xl border border-fieldline bg-white px-3 py-2 text-xs font-bold text-ink hover:bg-stonewarm disabled:opacity-50"
                              >
                                Batal
                              </button>
                            </div>
                          ) : (
                            <button
                              type="button"
                              onClick={() => setConfirmDeleteTechId(tech.id)}
                              className="min-h-[44px] rounded-xl border border-fieldline bg-white px-3.5 py-2 text-xs font-bold text-ink transition-colors hover:border-crimson hover:bg-blush hover:text-crimson-dark"
                            >
                              Hapus
                            </button>
                          )}
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </div>
            </section>
          </div>

          {/* Telegram Groups Configuration */}
          <div className="grid gap-7 lg:grid-cols-12">
            <section className="lg:col-span-5">
              <div className="rounded-3xl border border-line bg-white p-5 shadow-sm sm:p-6">
                <h2 className="text-base font-extrabold text-ink">Konfigurasi Grup Telegram</h2>
                <p className="mt-1 text-xs text-muted">
                  Masukkan Bot ke grup Telegram teknisi, lalu admin grup mengetik perintah{" "}
                  <code className="font-bold text-ink">/chatid</code> untuk mendapatkan Chat ID.
                </p>
                {IS_DEMO_MODE && (
                  <p className="mt-2.5 rounded-xl border border-[#D97706] bg-[#FEF3C7] px-3 py-2 text-xs font-semibold text-[#78350F]">
                    Simulasi visual saja: penyimpanan grup di mode pratinjau tidak terhubung ke
                    server atau Telegram Bot API.
                  </p>
                )}

                <form onSubmit={(e) => void handleSaveTelegramGroup(e)} className="mt-4 space-y-4">
                  <div>
                    <label htmlFor="tg_group_chat_id" className="block text-xs font-extrabold text-ink">
                      Chat ID Grup Telegram *
                    </label>
                    <input
                      id="tg_group_chat_id"
                      type="text"
                      inputMode="numeric"
                      required
                      value={groupChatIDInput}
                      onChange={(e) => setGroupChatIDInput(e.target.value)}
                      placeholder="Contoh: -1001234567890"
                      className="mt-1.5 block min-h-[46px] w-full rounded-xl border border-fieldline bg-cream px-3.5 py-2.5 text-sm text-ink placeholder:text-muted focus:border-crimson focus:bg-white focus:outline-none"
                    />
                  </div>

                  <div>
                    <label htmlFor="tg_group_title" className="block text-xs font-extrabold text-ink">
                      Nama Grup *
                    </label>
                    <input
                      id="tg_group_title"
                      type="text"
                      required
                      value={groupTitleInput}
                      onChange={(e) => setGroupTitleInput(e.target.value)}
                      placeholder="Contoh: Grup Teknisi Ruang Kelas"
                      className="mt-1.5 block min-h-[46px] w-full rounded-xl border border-fieldline bg-cream px-3.5 py-2.5 text-sm text-ink placeholder:text-muted focus:border-crimson focus:bg-white focus:outline-none"
                    />
                  </div>

                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div>
                      <label htmlFor="tg_group_purpose" className="block text-xs font-extrabold text-ink">
                        Peruntukan *
                      </label>
                      <select
                        id="tg_group_purpose"
                        value={groupPurposeInput}
                        onChange={(e) =>
                          setGroupPurposeInput(e.target.value as TelegramGroupPurpose)
                        }
                        className="mt-1.5 block min-h-[46px] w-full rounded-xl border border-fieldline bg-cream px-3 py-2.5 text-xs font-semibold text-ink focus:border-crimson focus:bg-white focus:outline-none"
                      >
                        <option value="TECHNICIAN_GROUP">Grup Teknisi</option>
                        <option value="ADMIN_ALERT">Alert Admin</option>
                        <option value="ESCALATION">Eskalasi SLA</option>
                      </select>
                    </div>

                    {groupPurposeInput === "TECHNICIAN_GROUP" && (
                      <div>
                        <label htmlFor="tg_group_spec" className="block text-xs font-extrabold text-ink">
                          Spesialisasi *
                        </label>
                        <select
                          id="tg_group_spec"
                          value={groupSpecInput}
                          onChange={(e) =>
                            setGroupSpecInput(e.target.value as LocationCategory)
                          }
                          className="mt-1.5 block min-h-[46px] w-full rounded-xl border border-fieldline bg-cream px-3 py-2.5 text-xs font-semibold text-ink focus:border-crimson focus:bg-white focus:outline-none"
                        >
                          <option value="CLASSROOM">Ruang Kelas</option>
                          <option value="PUBLIC_INFRASTRUCTURE">Infrastruktur Umum</option>
                        </select>
                      </div>
                    )}
                  </div>

                  <button
                    type="submit"
                    disabled={savingGroup}
                    className="min-h-[48px] w-full rounded-xl bg-ink px-4 py-3 text-sm font-extrabold text-white transition-colors hover:bg-crimson-dark disabled:opacity-50"
                  >
                    {savingGroup ? "Menyimpan Grup..." : "Simpan Konfigurasi Grup"}
                  </button>
                </form>
              </div>
            </section>

            <section className="lg:col-span-7">
              <div className="rounded-3xl border border-line bg-white p-5 shadow-sm sm:p-6">
                <div className="flex items-center justify-between border-b border-line pb-4">
                  <h2 className="text-base font-extrabold text-ink">
                    Grup Telegram Terdaftar ({tgGroups.length})
                  </h2>
                  <button
                    type="button"
                    onClick={() => void loadTelegramGroups()}
                    disabled={loadingGroups}
                    className="min-h-[44px] rounded-xl border border-fieldline bg-white px-3.5 py-2 text-xs font-bold text-ink hover:bg-stonewarm disabled:opacity-50"
                  >
                    {loadingGroups ? "Memuat..." : "Segarkan"}
                  </button>
                </div>

                <div className="mt-4 space-y-3">
                  {loadingGroups && tgGroups.length === 0 ? (
                    <div className="py-8 text-center text-sm font-medium text-muted">
                      Memuat daftar grup Telegram...
                    </div>
                  ) : tgGroups.length === 0 ? (
                    <div className="rounded-2xl border border-dashed border-fieldline px-4 py-8 text-center">
                      <p className="text-sm font-bold text-ink">Belum ada grup Telegram terdaftar</p>
                      <p className="mt-1 text-xs text-muted">
                        Daftarkan Chat ID grup Ruang Kelas dan Infrastruktur Umum melalui formulir
                        di samping agar notifikasi laporan terkirim ke teknisi.
                      </p>
                    </div>
                  ) : (
                    tgGroups.map((grp) => (
                      <div
                        key={grp.id}
                        className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-line bg-cream/40 p-4"
                      >
                        <div>
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-sm font-extrabold text-ink">{grp.title}</span>
                            <span
                              className={`rounded-lg border px-2 py-0.5 text-[11px] font-bold ${
                                grp.is_active
                                  ? "border-[#10B981] bg-[#D1FAE5] text-[#065F46]"
                                  : "border-crimson bg-blush text-crimson-dark"
                              }`}
                            >
                              {grp.is_active ? "Aktif" : "Nonaktif"}
                            </span>
                          </div>
                          <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-muted">
                            <code className="font-bold text-ink">{grp.chat_id}</code>
                            <span>{grp.purpose}</span>
                            {grp.specialization && <CategoryBadge category={grp.specialization} />}
                          </div>
                        </div>
                        <button
                          type="button"
                          onClick={() => void handleToggleTelegramGroupActive(grp)}
                          className={`min-h-[44px] rounded-xl border px-3.5 py-2 text-xs font-bold transition-colors ${
                            grp.is_active
                              ? "border-crimson bg-blush text-crimson-dark hover:bg-crimson hover:text-white"
                              : "border-[#10B981] bg-[#D1FAE5] text-[#065F46] hover:bg-[#A7F3D0]"
                          }`}
                        >
                          {grp.is_active ? "Nonaktifkan" : "Aktifkan"}
                        </button>
                      </div>
                    ))
                  )}
                </div>
              </div>
            </section>
          </div>
          </div>
        ) : (
          <div className="grid gap-7 lg:grid-cols-12">
            {/* Left Column: Reports Filter & Visual List */}
            <section className="lg:col-span-6">
              <div className="rounded-3xl border border-line bg-white p-5 shadow-sm sm:p-6">
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-4">
                  <h2 className="text-base font-extrabold text-ink">
                    Daftar Laporan ({totalReports})
                  </h2>
                  <button
                    type="button"
                    onClick={() => {
                      void loadReports(
                        page,
                        statusFilter,
                        categoryFilter,
                        priorityFilter,
                        searchQuery,
                        slaBreachedOnly
                      );
                      void loadSLASummary();
                    }}
                    disabled={loadingReports}
                    className="min-h-[44px] rounded-xl border border-fieldline bg-white px-3.5 py-2 text-xs font-bold text-ink hover:bg-stonewarm disabled:opacity-50"
                  >
                    {loadingReports ? "Memuat..." : "Segarkan"}
                  </button>
                </div>

                {/* Filter Controls with Explicit Labels */}
                <div className="mt-4 grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                  <div className="sm:col-span-3">
                    <label htmlFor="admin_search" className="block text-xs font-bold text-ink">
                      Pencarian
                    </label>
                    <input
                      id="admin_search"
                      type="search"
                      value={searchQuery}
                      onChange={(e) => {
                        const val = e.target.value;
                        setSearchQuery(val);
                        setPage(1);
                        void loadReports(
                          1,
                          statusFilter,
                          categoryFilter,
                          priorityFilter,
                          val,
                          slaBreachedOnly
                        );
                      }}
                      placeholder="Cari deskripsi, gedung, atau tiket..."
                      className="mt-1 block min-h-[44px] w-full rounded-xl border border-fieldline bg-cream px-3.5 py-2 text-xs text-ink placeholder:text-muted focus:border-crimson focus:bg-white focus:outline-none"
                    />
                  </div>

                  <div>
                    <label htmlFor="filter_status" className="block text-xs font-bold text-ink">
                      Status
                    </label>
                    <select
                      id="filter_status"
                      value={statusFilter}
                      onChange={(e) => {
                        const val = e.target.value;
                        setStatusFilter(val);
                        setPage(1);
                        void loadReports(
                          1,
                          val,
                          categoryFilter,
                          priorityFilter,
                          searchQuery,
                          slaBreachedOnly
                        );
                      }}
                      className="mt-1 block min-h-[44px] w-full rounded-xl border border-fieldline bg-cream px-2.5 py-2 text-xs font-semibold text-ink"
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
                  </div>

                  <div>
                    <label htmlFor="filter_category" className="block text-xs font-bold text-ink">
                      Area
                    </label>
                    <select
                      id="filter_category"
                      value={categoryFilter}
                      onChange={(e) => {
                        const val = e.target.value;
                        setCategoryFilter(val);
                        setPage(1);
                        void loadReports(
                          1,
                          statusFilter,
                          val,
                          priorityFilter,
                          searchQuery,
                          slaBreachedOnly
                        );
                      }}
                      className="mt-1 block min-h-[44px] w-full rounded-xl border border-fieldline bg-cream px-2.5 py-2 text-xs font-semibold text-ink"
                    >
                      <option value="">Semua Area</option>
                      <option value="CLASSROOM">Ruang Kelas</option>
                      <option value="PUBLIC_INFRASTRUCTURE">Infrastruktur Umum</option>
                    </select>
                  </div>

                  <div>
                    <label htmlFor="filter_priority" className="block text-xs font-bold text-ink">
                      Prioritas
                    </label>
                    <select
                      id="filter_priority"
                      value={priorityFilter}
                      onChange={(e) => {
                        const val = e.target.value;
                        setPriorityFilter(val);
                        setPage(1);
                        void loadReports(
                          1,
                          statusFilter,
                          categoryFilter,
                          val,
                          searchQuery,
                          slaBreachedOnly
                        );
                      }}
                      className="mt-1 block min-h-[44px] w-full rounded-xl border border-fieldline bg-cream px-2.5 py-2 text-xs font-semibold text-ink"
                    >
                      <option value="">Semua</option>
                      <option value="5">5: Kritis</option>
                      <option value="4">4: Tinggi</option>
                      <option value="3">3: Sedang</option>
                      <option value="2">2: Rendah</option>
                      <option value="1">1: Sangat Rendah</option>
                    </select>
                  </div>
                </div>

                {/* Reports List */}
                <div className="mt-4 space-y-3">
                  {loadingReports && reports.length === 0 ? (
                    <div className="py-8 text-center text-sm font-medium text-muted">
                      Memuat daftar laporan...
                    </div>
                  ) : reports.length === 0 ? (
                    <div className="rounded-2xl border border-dashed border-fieldline px-4 py-9 text-center">
                      <p className="text-sm font-bold text-ink">
                        Tidak ada laporan yang cocok dengan filter
                      </p>
                      <p className="mt-1 text-xs text-muted">
                        Reset pencarian atau pilih status lainnya untuk melihat laporan masuk.
                      </p>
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
                        {/* eslint-disable-next-line @next/next/no-img-element */}
                        <img
                          src={categoryThumbnail(rep.location_category)}
                          alt=""
                          width={160}
                          height={120}
                          loading="lazy"
                          className="h-16 w-16 shrink-0 rounded-xl border border-line object-cover"
                        />

                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="font-mono text-xs font-extrabold text-ink">
                                {rep.ticket_code}
                              </span>
                              <StatusBadge status={rep.status} />
                              <AIStatusBadge status={rep.ai_status} />
                              {(rep.review_breached ||
                                rep.response_breached ||
                                rep.resolution_breached) && (
                                <span className="rounded-lg border border-crimson bg-blush px-2 py-0.5 text-[11px] font-extrabold text-crimson-dark">
                                  SLA Terlewat
                                </span>
                              )}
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
                            {rep.assignee && (
                              <span className="rounded-lg bg-stonewarm px-2 py-0.5 text-xs font-semibold text-ink">
                                Teknisi: {rep.assignee.full_name}
                              </span>
                            )}
                          </div>
                        </div>
                      </button>
                    ))
                  )}
                </div>
              </div>
            </section>

            {/* Right Column: Report Detail, Manual Classification, Moderation & Audit */}
            <section className="lg:col-span-6">
              {!selectedReport ? (
                <div className="rounded-3xl border border-dashed border-fieldline bg-white p-10 text-center">
                  <p className="text-sm font-extrabold text-ink">Pilih satu laporan di kiri</p>
                  <p className="mt-1 text-xs text-muted">
                    Detail bukti foto/video, pengaturan prioritas, dan riwayat status akan tampil di
                    panel ini.
                  </p>
                </div>
              ) : (
                <div className="space-y-5">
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
                        {loadingDetail ? "Memuat..." : "Segarkan"}
                      </button>
                    </div>

                    <div className="mt-4 space-y-4 text-sm">
                      <div>
                        <div className="text-xs font-bold text-muted">Deskripsi Kerusakan</div>
                        <p className="mt-1 whitespace-pre-line text-ink">
                          {selectedReport.description}
                        </p>
                      </div>

                      <div className="grid gap-3 rounded-2xl border border-line bg-cream/70 p-4 sm:grid-cols-2">
                        <div>
                          <div className="text-xs font-bold text-muted">Klasifikasi Aktif</div>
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
                          {selectedReport.priority_reason && (
                            <p className="mt-1 text-xs text-muted">
                              <span className="font-bold text-ink">Alasan:</span>{" "}
                              {selectedReport.priority_reason}
                            </p>
                          )}
                        </div>

                        <div>
                          <div className="text-xs font-bold text-muted">Lokasi & Target Waktu</div>
                          <p className="mt-1 text-xs font-semibold text-ink">
                            {selectedReport.location.note || "Tanpa catatan lokasi"}
                          </p>
                          {selectedReport.location.maps_url ? (
                            <a
                              href={selectedReport.location.maps_url}
                              target="_blank"
                              rel="noreferrer"
                              className="mt-1 inline-block text-xs font-extrabold text-crimson underline hover:text-crimson-dark"
                            >
                              Lihat titik lokasi di Google Maps
                            </a>
                          ) : (
                            <p className="mt-1 text-xs text-muted">
                              Tanpa koordinat GPS (catatan lokasi manual)
                            </p>
                          )}
                          {selectedReport.sla.review_due_at && (
                            <div className="mt-2 text-xs text-ink">
                              <span className="font-bold">Batas Tinjauan Manual:</span>{" "}
                              {formatJakartaDate(selectedReport.sla.review_due_at)}
                              {selectedReport.sla.review_breached && (
                                <span className="ml-1.5 rounded bg-blush px-1.5 py-0.5 text-[10px] font-extrabold text-crimson-dark">
                                  Terlewat
                                </span>
                              )}
                            </div>
                          )}
                          <div className="mt-1.5 text-xs text-ink">
                            <span className="font-bold">Batas Respons:</span>{" "}
                            {formatJakartaDate(selectedReport.sla.response_due_at)}
                            {selectedReport.sla.response_breached && (
                              <span className="ml-1.5 rounded bg-blush px-1.5 py-0.5 text-[10px] font-extrabold text-crimson-dark">
                                Terlewat
                              </span>
                            )}
                          </div>
                          <div className="text-xs text-ink">
                            <span className="font-bold">Batas Selesai:</span>{" "}
                            {formatJakartaDate(selectedReport.sla.resolution_due_at)}
                            {selectedReport.sla.resolution_breached && (
                              <span className="ml-1.5 rounded bg-blush px-1.5 py-0.5 text-[10px] font-extrabold text-crimson-dark">
                                Terlewat
                              </span>
                            )}
                          </div>
                        </div>
                      </div>

                      {/* Attachments */}
                      <div>
                        <div className="text-xs font-bold text-muted">
                          Bukti Lampiran ({selectedReport.attachments?.length || 0})
                        </div>
                        {!selectedReport.attachments ||
                        selectedReport.attachments.length === 0 ? (
                          <p className="mt-1 text-xs text-muted">Belum ada bukti lampiran.</p>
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
                                      <span className="font-bold text-ink">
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
                                  className="overflow-hidden rounded-2xl border border-line bg-cream"
                                >
                                  {/* eslint-disable-next-line @next/next/no-img-element */}
                                  <img
                                    src={att.url}
                                    alt={att.original_filename || att.kind}
                                    width={320}
                                    height={192}
                                    className="h-24 w-full object-cover"
                                  />
                                  <div className="flex items-center justify-between bg-white px-2.5 py-1.5 text-[11px]">
                                    <span className="font-bold text-ink">
                                      {formatAttachmentKindLabel(att.kind)}
                                    </span>
                                    <span className="text-muted">
                                      {formatFileSize(att.size_bytes)}
                                    </span>
                                  </div>
                                </a>
                              )
                            )}
                          </div>
                        )}
                      </div>
                    </div>
                  </div>

                  {/* Manual Classification / AI Override Form */}
                  {selectedReport.status !== "COMPLETED" &&
                    selectedReport.status !== "REJECTED" && (
                      <div className="rounded-3xl border border-crimson/35 bg-white p-5 shadow-sm sm:p-6">
                        <h3 className="text-sm font-extrabold text-ink">
                          Tetapkan Kategori & Prioritas
                        </h3>

                        <form
                          onSubmit={(e) => void handleSaveClassification(e)}
                          className="mt-3 space-y-3"
                        >
                          <div className="grid gap-3 sm:grid-cols-2">
                            <div>
                              <label
                                htmlFor="edit_category"
                                className="block text-xs font-bold text-ink"
                              >
                                Area *
                              </label>
                              <select
                                id="edit_category"
                                value={editCategory}
                                onChange={(e) =>
                                  setEditCategory(e.target.value as LocationCategory)
                                }
                                className="mt-1 block min-h-[44px] w-full rounded-xl border border-fieldline bg-cream px-3 py-2 text-xs font-semibold text-ink"
                              >
                                <option value="CLASSROOM">Fasilitas Ruang Kelas</option>
                                <option value="PUBLIC_INFRASTRUCTURE">Infrastruktur Umum</option>
                              </select>
                            </div>

                            <div>
                              <label
                                htmlFor="edit_priority"
                                className="block text-xs font-bold text-ink"
                              >
                                Prioritas *
                              </label>
                              <select
                                id="edit_priority"
                                value={editPriority}
                                onChange={(e) => setEditPriority(Number(e.target.value))}
                                className="mt-1 block min-h-[44px] w-full rounded-xl border border-fieldline bg-cream px-3 py-2 text-xs font-semibold text-ink"
                              >
                                <option value={5}>5: Kritis (Respons &lt; 15m)</option>
                                <option value={4}>4: Tinggi (Respons &lt; 1h)</option>
                                <option value={3}>3: Sedang (Respons &lt; 4h)</option>
                                <option value={2}>2: Rendah (Respons &lt; 12h)</option>
                                <option value={1}>1: Sangat Rendah (Respons &lt; 12h)</option>
                              </select>
                            </div>
                          </div>

                          <div>
                            <label
                              htmlFor="edit_reason"
                              className="block text-xs font-bold text-ink"
                            >
                              Alasan Perubahan *
                            </label>
                            <textarea
                              id="edit_reason"
                              required
                              minLength={3}
                              maxLength={500}
                              rows={2}
                              value={editReason}
                              onChange={(e) => setEditReason(e.target.value)}
                              placeholder="Tulis alasan penetapan atau koreksi prioritas..."
                              className="mt-1 block w-full rounded-xl border border-fieldline bg-cream px-3.5 py-2 text-xs text-ink placeholder:text-muted focus:border-crimson focus:bg-white focus:outline-none"
                            />
                          </div>

                          <button
                            type="submit"
                            disabled={savingClass}
                            className="min-h-[44px] w-full rounded-xl bg-crimson px-4 py-2.5 text-xs font-extrabold text-white transition-colors hover:bg-crimson-dark disabled:opacity-50"
                          >
                            {savingClass ? "Menyimpan..." : "Simpan Klasifikasi"}
                          </button>
                        </form>
                      </div>
                    )}

                  {/* Admin Moderation Actions */}
                  <div className="rounded-3xl border border-line bg-white p-5 shadow-sm sm:p-6">
                    <h3 className="text-sm font-extrabold text-ink">Tindakan Laporan</h3>
                    <div className="mt-3 space-y-3">
                      <div>
                        <label htmlFor="mod_reason" className="block text-xs font-bold text-ink">
                          Catatan / Alasan Tindakan
                        </label>
                        <input
                          id="mod_reason"
                          type="text"
                          value={modReason}
                          onChange={(e) => setModReason(e.target.value)}
                          placeholder="Wajib minimal 3 karakter untuk tolak atau buka ulang..."
                          className="mt-1 block min-h-[44px] w-full rounded-xl border border-fieldline bg-cream px-3.5 py-2 text-xs text-ink placeholder:text-muted focus:border-crimson focus:bg-white focus:outline-none"
                        />
                      </div>
                      <div className="flex flex-wrap gap-2">
                        {(selectedReport.status === "SUBMITTED" ||
                          selectedReport.status === "NEEDS_REVIEW" ||
                          selectedReport.status === "DISPATCHED") && (
                          <button
                            type="button"
                            disabled={savingMod}
                            onClick={() => void handleModAction("reject")}
                            className="min-h-[44px] rounded-xl border border-crimson bg-blush px-3.5 py-2 text-xs font-bold text-crimson-dark hover:bg-crimson hover:text-white disabled:opacity-50"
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
                            className="min-h-[44px] rounded-xl border border-[#D97706] bg-[#FEF3C7] px-3.5 py-2 text-xs font-bold text-[#78350F] hover:bg-[#FDE68A] disabled:opacity-50"
                          >
                            Lepas Penugasan Teknisi
                          </button>
                        )}
                        {selectedReport.status === "COMPLETED" && (
                          <button
                            type="button"
                            disabled={savingMod}
                            onClick={() => void handleModAction("reopen")}
                            className="min-h-[44px] rounded-xl border border-fieldline bg-stonewarm px-3.5 py-2 text-xs font-bold text-ink hover:bg-line disabled:opacity-50"
                          >
                            Buka Kembali Laporan
                          </button>
                        )}
                      </div>
                    </div>
                  </div>

                  {/* Audit Trail of Classification Changes & Status History */}
                  <div className="rounded-3xl border border-line bg-white p-5 shadow-sm sm:p-6">
                    <h3 className="text-sm font-extrabold text-ink">
                      Riwayat Klasifikasi ({classChanges.length})
                    </h3>
                    {classChanges.length === 0 ? (
                      <p className="mt-1.5 text-xs text-muted">
                        Belum ada perubahan klasifikasi manual.
                      </p>
                    ) : (
                      <div className="mt-3 space-y-2.5">
                        {classChanges.map((c) => (
                          <div
                            key={c.id}
                            className="rounded-2xl border border-line bg-cream/70 p-3 text-xs"
                          >
                            <div className="flex flex-wrap items-center justify-between gap-2 font-bold text-ink">
                              <span>
                                {formatCategoryLabel(c.old_location_category)} (prioritas{" "}
                                {c.old_priority_score ?? "-"}) ke{" "}
                                {formatCategoryLabel(c.new_location_category)} (prioritas{" "}
                                {c.new_priority_score})
                              </span>
                              <span className="text-muted">{formatJakartaDate(c.created_at)}</span>
                            </div>
                            <p className="mt-1 text-muted">
                              <span className="font-semibold text-ink">Alasan:</span> {c.reason}
                            </p>
                          </div>
                        ))}
                      </div>
                    )}

                    <h3 className="mt-5 text-sm font-extrabold text-ink">
                      Riwayat Status ({history.length})
                    </h3>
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
                            <span className="text-muted">{formatJakartaDate(h.created_at)}</span>
                          </div>
                          {h.note && <p className="mt-0.5 text-muted">{h.note}</p>}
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
