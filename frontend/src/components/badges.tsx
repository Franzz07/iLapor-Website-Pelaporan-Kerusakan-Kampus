"use client";

import React from "react";
import { AIStatus, LocationCategory, ReportStatus } from "@/lib/api";

export function formatJakartaDate(iso?: string | null): string {
  if (!iso) return "—";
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
  if (!category) return "Belum Diklasifikasi";
  if (category === "CLASSROOM") return "Fasilitas Ruang Kelas";
  if (category === "PUBLIC_INFRASTRUCTURE") return "Infrastruktur Umum";
  return category;
}

export function formatStatusLabel(status?: ReportStatus | string | null): string {
  if (!status) return "—";
  const labels: Record<string, string> = {
    SUBMITTED: "Terkirim",
    NEEDS_REVIEW: "Perlu Ditinjau",
    DISPATCHED: "Menunggu Teknisi",
    ASSIGNED: "Ditugaskan",
    IN_PROGRESS: "Sedang Dikerjakan",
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
  return kind || "Foto";
}

export function StatusBadge({ status }: { status: ReportStatus }) {
  const styles: Record<ReportStatus, { label: string; cls: string }> = {
    SUBMITTED: {
      label: "Terkirim",
      cls: "bg-slate-100 text-slate-800 border-slate-300",
    },
    NEEDS_REVIEW: {
      label: "Perlu Ditinjau",
      cls: "bg-amber-100 text-amber-900 border-amber-300",
    },
    DISPATCHED: {
      label: "Menunggu Teknisi",
      cls: "bg-blue-100 text-blue-800 border-blue-300",
    },
    ASSIGNED: {
      label: "Ditugaskan",
      cls: "bg-indigo-100 text-indigo-800 border-indigo-300",
    },
    IN_PROGRESS: {
      label: "Sedang Dikerjakan",
      cls: "bg-purple-100 text-purple-800 border-purple-300",
    },
    COMPLETED: {
      label: "Selesai",
      cls: "bg-emerald-100 text-emerald-800 border-emerald-300",
    },
    REJECTED: {
      label: "Ditolak",
      cls: "bg-red-100 text-red-800 border-red-300",
    },
  };
  const info = styles[status] || {
    label: formatStatusLabel(status),
    cls: "bg-slate-100 text-slate-700 border-slate-200",
  };
  return (
    <span
      className={`inline-flex items-center rounded-full border px-2.5 py-0.5 text-xs font-semibold ${info.cls}`}
    >
      {info.label}
    </span>
  );
}

export function AIStatusBadge({ status }: { status: AIStatus }) {
  const styles: Record<AIStatus, { label: string; cls: string }> = {
    PENDING: { label: "Menunggu Klasifikasi", cls: "bg-slate-100 text-slate-700" },
    PROCESSING: { label: "Sedang Diklasifikasi", cls: "bg-sky-100 text-sky-800" },
    COMPLETED: { label: "Terklasifikasi", cls: "bg-teal-100 text-teal-800" },
    FAILED: { label: "Tinjauan Manual", cls: "bg-rose-100 text-rose-800" },
    SKIPPED: { label: "Klasifikasi Manual", cls: "bg-zinc-100 text-zinc-700" },
  };
  const info = styles[status] || { label: status, cls: "bg-slate-100 text-slate-700" };
  return (
    <span className={`inline-flex items-center rounded-md px-2 py-0.5 text-xs font-medium ${info.cls}`}>
      {info.label}
    </span>
  );
}

export function CategoryBadge({ category }: { category: LocationCategory | null }) {
  if (!category) {
    return (
      <span className="inline-flex items-center rounded-md border border-amber-200 bg-amber-50 px-2.5 py-0.5 text-xs font-medium text-amber-800">
        Belum Diklasifikasi
      </span>
    );
  }
  const isClassroom = category === "CLASSROOM";
  return (
    <span
      className={`inline-flex items-center rounded-md border px-2.5 py-0.5 text-xs font-medium ${
        isClassroom
          ? "border-cyan-200 bg-cyan-50 text-cyan-900"
          : "border-orange-200 bg-orange-50 text-orange-900"
      }`}
    >
      {isClassroom ? "Fasilitas Ruang Kelas" : "Infrastruktur Umum"}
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
      <span className="inline-flex items-center rounded-md border border-slate-200 bg-slate-50 px-2.5 py-0.5 text-xs font-medium text-slate-600">
        Prioritas: —
      </span>
    );
  }
  const styles: Record<number, string> = {
    5: "bg-red-600 text-white border-red-700",
    4: "bg-orange-100 text-orange-900 border-orange-300",
    3: "bg-amber-100 text-amber-900 border-amber-300",
    2: "bg-blue-100 text-blue-900 border-blue-300",
    1: "bg-slate-100 text-slate-800 border-slate-300",
  };
  const labels: Record<number, string> = {
    5: "Prioritas Kritis",
    4: "Prioritas Tinggi",
    3: "Prioritas Sedang",
    2: "Prioritas Rendah",
    1: "Prioritas Sangat Rendah",
  };
  const sourceLabel = source === "ADMIN" ? "Admin" : source === "AI" ? "Otomatis" : null;
  return (
    <span
      className={`inline-flex items-center gap-1 rounded-md border px-2.5 py-0.5 text-xs font-semibold ${
        styles[score] || styles[3]
      }`}
    >
      <span>{labels[score] || `Prioritas ${score}`}</span>
      {sourceLabel && <span className="opacity-80">· {sourceLabel}</span>}
    </span>
  );
}
