"use client";

import React from "react";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { IS_DEMO_MODE } from "@/lib/api";
import { setDemoRole } from "@/lib/demo-data";

export function DemoModeBanner() {
  const pathname = usePathname();
  const router = useRouter();

  if (!IS_DEMO_MODE) {
    return null;
  }

  const goToRole = (role: "REPORTER" | "ADMIN", href: string) => {
    setDemoRole(role);
    if (pathname === href) {
      router.refresh();
    } else {
      router.push(href);
    }
  };

  return (
    <aside
      aria-label="Informasi Mode Pratinjau UI"
      className="border-b border-[#D97706] bg-[#FEF3C7] text-[#78350F]"
    >
      <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-2.5 px-4 py-2.5 text-xs sm:px-6">
        <div className="flex min-w-0 flex-1 items-start gap-2 sm:items-center">
          <span className="mt-0.5 inline-flex shrink-0 items-center rounded-md bg-[#B45309] px-2 py-0.5 text-[10px] font-extrabold uppercase tracking-wide text-white sm:mt-0">
            Mode Pratinjau UI
          </span>
          <p className="font-semibold leading-snug">
            Tampilan ini memakai <strong className="font-extrabold">data contoh simulasi</strong>{" "}
            (bukan laporan sungguhan). Backend tidak tersambung sehingga semua perubahan hanya
            sementara di browser dan tidak tersimpan ke server.
          </p>
        </div>

        <nav aria-label="Pindah tampilan pratinjau" className="flex flex-wrap items-center gap-1.5">
          <Link
            href="/"
            className={`inline-flex min-h-[36px] items-center rounded-lg border px-2.5 py-1 text-[11px] font-bold transition-colors ${
              pathname === "/"
                ? "border-[#78350F] bg-[#78350F] text-white"
                : "border-[#B45309]/40 bg-white text-[#78350F] hover:bg-[#FDE68A]"
            }`}
          >
            Beranda
          </Link>
          <button
            type="button"
            onClick={() => goToRole("REPORTER", "/reporter")}
            className={`inline-flex min-h-[36px] items-center rounded-lg border px-2.5 py-1 text-[11px] font-bold transition-colors ${
              pathname === "/reporter"
                ? "border-[#78350F] bg-[#78350F] text-white"
                : "border-[#B45309]/40 bg-white text-[#78350F] hover:bg-[#FDE68A]"
            }`}
          >
            Pratinjau Pelapor
          </button>
          <button
            type="button"
            onClick={() => goToRole("ADMIN", "/admin")}
            className={`inline-flex min-h-[36px] items-center rounded-lg border px-2.5 py-1 text-[11px] font-bold transition-colors ${
              pathname === "/admin"
                ? "border-[#78350F] bg-[#78350F] text-white"
                : "border-[#B45309]/40 bg-white text-[#78350F] hover:bg-[#FDE68A]"
            }`}
          >
            Pratinjau Admin
          </button>
        </nav>
      </div>
    </aside>
  );
}

export function BackendOfflineCard({
  pageTitle,
  message,
  onRetry,
}: {
  pageTitle: string;
  message: string;
  onRetry: () => void;
}) {
  return (
    <main
      id="konten-utama"
      className="flex min-h-screen items-center justify-center bg-canvas px-4 py-10 sm:px-6"
    >
      <div className="w-full max-w-lg rounded-3xl border border-line bg-white p-6 shadow-sm sm:p-8">
        <div className="inline-flex items-center rounded-xl border border-[#D97706] bg-[#FEF3C7] px-3 py-1 text-xs font-extrabold text-[#78350F]">
          Layanan Backend Tidak Aktif
        </div>
        <h1 className="mt-4 text-xl font-extrabold tracking-tight text-ink sm:text-2xl">
          {pageTitle} Belum Dapat Dimuat
        </h1>
        <p className="mt-2 text-sm leading-relaxed text-muted">{message}</p>
        <p className="mt-2 text-xs leading-relaxed text-muted">
          Untuk demo penuh (login akun asli, database PostgreSQL, analisis Gemini Vision AI, dan
          notifikasi Telegram Bot), jalankan stack lokal menggunakan{" "}
          <code className="rounded bg-stonewarm px-1.5 py-0.5 font-bold text-ink">
            docker compose up
          </code>
          .
        </p>

        <div className="mt-6 flex flex-wrap items-center gap-3">
          <button
            type="button"
            onClick={onRetry}
            className="inline-flex min-h-[44px] items-center justify-center rounded-xl bg-crimson px-5 py-2.5 text-sm font-extrabold text-white transition-colors hover:bg-crimson-dark"
          >
            Coba Lagi
          </button>
          <Link
            href="/"
            className="inline-flex min-h-[44px] items-center justify-center rounded-xl border border-fieldline bg-white px-5 py-2.5 text-sm font-bold text-ink transition-colors hover:bg-stonewarm"
          >
            Kembali ke Beranda
          </Link>
        </div>
      </div>
    </main>
  );
}
