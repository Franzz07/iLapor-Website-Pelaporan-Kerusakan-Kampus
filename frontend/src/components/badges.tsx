"use client";

import React from "react";
import { AIStatus, LocationCategory, ReportStatus } from "@/lib/api";

export function formatJakartaDate(iso?: string | null): string {
  if (!iso) return "-";
  try {
    return new Intl.DateTimeFormat("id-ID", {
      dateStyle: "medium",
      timeStyle: "short",
      timeZone: "Asia/Jakarta",
    }).format(new Date(iso));
  } catch {
    return iso;
  }
}

export function formatCategoryLabel(category?: LocationCategory | string | null): string {
  if (!category) return "Menunggu Kategori";
  if (category === "CLASSROOM") return "Ruang Kelas";
  if (category === "PUBLIC_INFRASTRUCTURE") return "Infrastruktur Umum";
  return category;
}

export function formatStatusLabel(status?: ReportStatus | string | null): string {
  if (!status) return "-";
  const labels: Record<string, string> = {
    SUBMITTED: "Terkirim",
    NEEDS_REVIEW: "Perlu Ditinjau",
    DISPATCHED: "Menunggu Teknisi",
    ASSIGNED: "Ditugaskan",
    IN_PROGRESS: "Dikerjakan",
    COMPLETED: "Selesai",
    REJECTED: "Ditolak",
  };
  return labels[status] || status;
}

export function formatActorLabel(actorType?: string | null): string {
  if (!actorType) return "Sistem";
  const labels: Record<string, string> = {
    REPORTER: "Pelapor",
    ADMIN: "Admin",
    TECHNICIAN: "Teknisi",
    AI: "Klasifikasi Otomatis",
    SYSTEM: "Sistem",
  };
  return labels[actorType] || actorType;
}

export function formatAttachmentKindLabel(kind?: string | null): string {
  if (kind === "BEFORE") return "Kondisi Awal";
  if (kind === "AFTER") return "Hasil Perbaikan";
  return kind || "Bukti";
}

export function isVideoMimeType(mimeType?: string | null): boolean {
  return Boolean(mimeType && mimeType.toLowerCase().startsWith("video/"));
}

export function formatFileSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 KB";
  const mb = 1024 * 1024;
  if (bytes >= mb) {
    return `${(bytes / mb).toFixed(1)} MB`;
  }
  return `${Math.max(1, Math.round(bytes / 1024))} KB`;
}

export function StatusBadge({ status }: { status: ReportStatus }) {
  const styles: Record<ReportStatus, { label: string; cls: string; mark: string }> = {
    SUBMITTED: {
      label: "Terkirim",
      cls: "bg-[#F5F2EE] text-[#292524] border-[#ACA399]",
      mark: "○",
    },
    NEEDS_REVIEW: {
      label: "Perlu Ditinjau",
      cls: "bg-[#FEF3C7] text-[#78350F] border-[#D97706]",
      mark: "!",
    },
    DISPATCHED: {
      label: "Menunggu Teknisi",
      cls: "bg-[#DBEAFE] text-[#1E3A8A] border-[#3B82F6]",
      mark: "◌",
    },
    ASSIGNED: {
      label: "Ditugaskan",
      cls: "bg-[#E0E7FF] text-[#312E81] border-[#6366F1]",
      mark: "◐",
    },
    IN_PROGRESS: {
      label: "Dikerjakan",
      cls: "bg-[#F3E8FF] text-[#581C87] border-[#9333EA]",
      mark: "◑",
    },
    COMPLETED: {
      label: "Selesai",
      cls: "bg-[#D1FAE5] text-[#065F46] border-[#10B981]",
      mark: "✓",
    },
    REJECTED: {
      label: "Ditolak",
      cls: "bg-blush text-crimson-dark border-crimson",
      mark: "✕",
    },
  };
  const info = styles[status] || {
    label: formatStatusLabel(status),
    cls: "bg-[#F5F2EE] text-[#292524] border-[#ACA399]",
    mark: "○",
  };
  return (
    <span
      className={`inline-flex items-center gap-1 rounded-lg border px-2 py-0.5 text-xs font-semibold ${info.cls}`}
    >
      <span aria-hidden="true" className="text-[10px] font-bold">
        {info.mark}
      </span>
      <span>{info.label}</span>
    </span>
  );
}

export function AIStatusBadge({ status }: { status: AIStatus }) {
  const styles: Record<AIStatus, { label: string; cls: string }> = {
    PENDING: { label: "Antrean Klasifikasi", cls: "bg-[#F5F2EE] text-[#44403C] border-[#ACA399]" },
    PROCESSING: { label: "Sedang Diklasifikasi", cls: "bg-[#DBEAFE] text-[#1E3A8A] border-[#60A5FA]" },
    COMPLETED: { label: "Terklasifikasi", cls: "bg-[#D1FAE5] text-[#065F46] border-[#34D399]" },
    FAILED: { label: "Tinjauan Admin", cls: "bg-[#FEF3C7] text-[#78350F] border-[#F59E0B]" },
    SKIPPED: { label: "Klasifikasi Admin", cls: "bg-[#F5F2EE] text-[#292524] border-[#ACA399]" },
  };
  const info = styles[status] || {
    label: status,
    cls: "bg-[#F5F2EE] text-[#292524] border-[#ACA399]",
  };
  return (
    <span className={`inline-flex items-center rounded-lg border px-2 py-0.5 text-xs font-medium ${info.cls}`}>
      {info.label}
    </span>
  );
}

export function CategoryBadge({ category }: { category: LocationCategory | null }) {
  if (!category) {
    return (
      <span className="inline-flex items-center rounded-lg border border-[#D97706] bg-[#FEF3C7] px-2 py-0.5 text-xs font-medium text-[#78350F]">
        Menunggu Kategori
      </span>
    );
  }
  const isClassroom = category === "CLASSROOM";
  return (
    <span
      className={`inline-flex items-center rounded-lg border px-2 py-0.5 text-xs font-medium ${
        isClassroom
          ? "border-crimson/40 bg-blush text-crimson-dark"
          : "border-[#8C827A] bg-stonewarm text-ink"
      }`}
    >
      {isClassroom ? "Ruang Kelas" : "Infrastruktur Umum"}
    </span>
  );
}

export function PriorityBadge({
  score,
  source,
}: {
  score: number | null;
  source?: "AI" | "ADMIN";
}) {
  if (score === null || score === undefined) {
    return (
      <span className="inline-flex items-center rounded-lg border border-[#ACA399] bg-[#F5F2EE] px-2 py-0.5 text-xs font-medium text-[#44403C]">
        Prioritas: Menunggu
      </span>
    );
  }
  const styles: Record<number, string> = {
    5: "bg-crimson text-white border-crimson-deep",
    4: "bg-[#FFEDD5] text-[#7C2D12] border-[#EA580C]",
    3: "bg-[#FEF3C7] text-[#78350F] border-[#D97706]",
    2: "bg-[#DBEAFE] text-[#1E3A8A] border-[#3B82F6]",
    1: "bg-[#F5F2EE] text-[#292524] border-[#8C827A]",
  };
  const labels: Record<number, string> = {
    5: "Kritis",
    4: "Tinggi",
    3: "Sedang",
    2: "Rendah",
    1: "Sangat Rendah",
  };
  const sourceLabel = source === "ADMIN" ? "Admin" : source === "AI" ? "Otomatis" : null;
  return (
    <span
      className={`inline-flex items-center gap-1 rounded-lg border px-2 py-0.5 text-xs font-semibold ${
        styles[score] || styles[3]
      }`}
    >
      <span>{labels[score] || `P${score}`}</span>
      {sourceLabel && <span className="opacity-85">· {sourceLabel}</span>}
    </span>
  );
}
