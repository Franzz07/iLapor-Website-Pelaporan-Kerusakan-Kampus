"use client";

import React, { useEffect, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { api, AuthUser } from "@/lib/api";

export default function HomePage() {
  const router = useRouter();
  const [user, setUser] = useState<AuthUser | null>(null);
  const [loggingOut, setLoggingOut] = useState(false);

  useEffect(() => {
    let active = true;
    api
      .getMe()
      .then(async (u) => {
        if (!active) return;
        if (u.role === "REPORTER" || u.role === "ADMIN") {
          setUser(u);
        } else {
          await api.logout().catch(() => null);
        }
      })
      .catch(() => {
        // Pengunjung belum login
      });
    return () => {
      active = false;
    };
  }, []);

  const handleCreateReportClick = () => {
    if (user?.role === "REPORTER") {
      router.push("/reporter");
    } else if (user?.role === "ADMIN") {
      router.push("/admin");
    } else {
      router.push("/login");
    }
  };

  const handleLogout = async () => {
    setLoggingOut(true);
    try {
      await api.logout();
      setUser(null);
    } catch {
      // Abaikan error saat keluar
    } finally {
      setLoggingOut(false);
    }
  };

  return (
    <div className="flex min-h-screen flex-col bg-slate-50 text-slate-900">
      {/* Header Navigasi */}
      <header className="sticky top-0 z-30 border-b border-slate-200 bg-white/95 backdrop-blur">
        <div className="mx-auto flex max-w-6xl items-center justify-between px-4 py-4 sm:px-6">
          <Link
            href="/"
            className="flex items-center gap-2.5 text-lg font-bold tracking-tight text-slate-900"
          >
            <span className="inline-flex h-8 w-8 items-center justify-center rounded-lg bg-slate-900 text-sm font-bold text-white">
              iL
            </span>
            <span>iLapor Tel-U</span>
          </Link>

          {user ? (
            <div className="flex items-center gap-3">
              <span className="hidden text-xs font-medium text-slate-600 sm:inline">
                {user.full_name}
              </span>
              <Link
                href={user.role === "ADMIN" ? "/admin" : "/reporter"}
                className="rounded-lg bg-slate-900 px-4 py-2 text-xs font-semibold text-white shadow-sm transition hover:bg-slate-800 sm:text-sm"
              >
                {user.role === "ADMIN" ? "Dashboard Admin" : "Dashboard Pelapor"}
              </Link>
              <button
                type="button"
                onClick={() => void handleLogout()}
                disabled={loggingOut}
                className="rounded-lg border border-slate-300 bg-white px-3.5 py-2 text-xs font-semibold text-slate-700 transition hover:bg-slate-100 disabled:opacity-50 sm:text-sm"
              >
                {loggingOut ? "Keluar..." : "Keluar"}
              </button>
            </div>
          ) : (
            <div className="flex items-center gap-3">
              <Link
                href="/login"
                className="rounded-lg border border-slate-300 bg-white px-4 py-2 text-xs font-semibold text-slate-800 transition hover:bg-slate-100 sm:text-sm"
              >
                Masuk
              </Link>
              <Link
                href="/register"
                className="rounded-lg bg-slate-900 px-4 py-2 text-xs font-semibold text-white shadow-sm transition hover:bg-slate-800 sm:text-sm"
              >
                Daftar Pelapor
              </Link>
            </div>
          )}
        </div>
      </header>

      {/* Main Content */}
      <main className="flex-1">
        {/* Hero Section */}
        <section className="mx-auto max-w-4xl px-4 pb-16 pt-16 text-center sm:px-6 sm:pb-20 sm:pt-24">
          <h1 className="text-4xl font-extrabold tracking-tight text-slate-900 sm:text-5xl">
            iLapor Tel-U
          </h1>
          <p className="mx-auto mt-5 max-w-2xl text-base leading-relaxed text-slate-600 sm:text-lg">
            Temukan fasilitas kampus yang rusak? Laporkan melalui iLapor dengan mengisi informasi
            kerusakan dan mengunggah foto. Pantau perkembangan laporanmu hingga selesai.
          </p>

          <div className="mt-9 flex flex-wrap items-center justify-center gap-4">
            <button
              type="button"
              onClick={handleCreateReportClick}
              className="rounded-xl bg-slate-900 px-6 py-3 text-sm font-semibold text-white shadow-sm transition hover:bg-slate-800"
            >
              Buat Laporan
            </button>
            <Link
              href="/login"
              className="rounded-xl border border-slate-300 bg-white px-6 py-3 text-sm font-semibold text-slate-800 shadow-sm transition hover:bg-slate-100"
            >
              Masuk
            </Link>
          </div>
        </section>

        {/* Cara Membuat Laporan Section */}
        <section className="border-t border-slate-200 bg-white py-16 sm:py-20">
          <div className="mx-auto max-w-6xl px-4 sm:px-6">
            <div className="mx-auto max-w-2xl text-center">
              <h2 className="text-2xl font-bold tracking-tight text-slate-900 sm:text-3xl">
                Bagaimana Cara Membuat Laporan?
              </h2>
            </div>

            <div className="mt-12 grid gap-8 sm:grid-cols-3">
              {/* Langkah 1 */}
              <div className="flex flex-col rounded-2xl border border-slate-200 bg-slate-50/60 p-6">
                <div className="flex h-12 w-12 items-center justify-center rounded-xl bg-slate-900 text-white shadow-sm">
                  <svg
                    className="h-6 w-6"
                    fill="none"
                    viewBox="0 0 24 24"
                    stroke="currentColor"
                    strokeWidth={1.8}
                    aria-hidden="true"
                  >
                    <path
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      d="M15.75 6a3.75 3.75 0 1 1-7.5 0 3.75 3.75 0 0 1 7.5 0ZM4.501 20.118a7.5 7.5 0 0 1 14.998 0A17.933 17.933 0 0 1 12 21.75c-2.676 0-5.216-.584-7.499-1.632Z"
                    />
                  </svg>
                </div>
                <span className="mt-5 text-xs font-semibold uppercase tracking-wider text-slate-500">
                  Langkah 1
                </span>
                <h3 className="mt-1 text-lg font-bold text-slate-900">Masuk ke iLapor</h3>
                <p className="mt-2 text-sm leading-relaxed text-slate-600">
                  Daftar akun jika belum memiliki akun, kemudian masuk menggunakan email dan
                  password.
                </p>
              </div>

              {/* Langkah 2 */}
              <div className="flex flex-col rounded-2xl border border-slate-200 bg-slate-50/60 p-6">
                <div className="flex h-12 w-12 items-center justify-center rounded-xl bg-slate-900 text-white shadow-sm">
                  <svg
                    className="h-6 w-6"
                    fill="none"
                    viewBox="0 0 24 24"
                    stroke="currentColor"
                    strokeWidth={1.8}
                    aria-hidden="true"
                  >
                    <path
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      d="M6.827 6.175A2.31 2.31 0 0 1 5.186 7.23c-.38.054-.757.112-1.134.175C2.999 7.58 2.25 8.507 2.25 9.574V18a2.25 2.25 0 0 0 2.25 2.25h15A2.25 2.25 0 0 0 21.75 18V9.574c0-1.067-.75-1.994-1.802-2.169a47.865 47.865 0 0 0-1.134-.175 2.31 2.31 0 0 1-1.64-1.055l-.822-1.316a2.192 2.192 0 0 0-1.736-1.039 48.774 48.774 0 0 0-5.232 0 2.192 2.192 0 0 0-1.736 1.039l-.821 1.316Z"
                    />
                    <path
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      d="M16.5 12.75a4.5 4.5 0 1 1-9 0 4.5 4.5 0 0 1 9 0ZM18.75 10.5h.008v.008h-.008V10.5Z"
                    />
                  </svg>
                </div>
                <span className="mt-5 text-xs font-semibold uppercase tracking-wider text-slate-500">
                  Langkah 2
                </span>
                <h3 className="mt-1 text-lg font-bold text-slate-900">Buat laporan kerusakan</h3>
                <p className="mt-2 text-sm leading-relaxed text-slate-600">
                  Isi informasi fasilitas yang rusak, pilih lokasi atau kategori, lalu unggah foto
                  sebagai bukti.
                </p>
              </div>

              {/* Langkah 3 */}
              <div className="flex flex-col rounded-2xl border border-slate-200 bg-slate-50/60 p-6">
                <div className="flex h-12 w-12 items-center justify-center rounded-xl bg-slate-900 text-white shadow-sm">
                  <svg
                    className="h-6 w-6"
                    fill="none"
                    viewBox="0 0 24 24"
                    stroke="currentColor"
                    strokeWidth={1.8}
                    aria-hidden="true"
                  >
                    <path
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      d="M9 12.75 11.25 15 15 9.75M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z"
                    />
                  </svg>
                </div>
                <span className="mt-5 text-xs font-semibold uppercase tracking-wider text-slate-500">
                  Langkah 3
                </span>
                <h3 className="mt-1 text-lg font-bold text-slate-900">
                  Pantau perkembangan laporan
                </h3>
                <p className="mt-2 text-sm leading-relaxed text-slate-600">
                  Lihat status laporan melalui dashboard dan pantau perkembangannya hingga selesai.
                </p>
              </div>
            </div>
          </div>
        </section>
      </main>

      {/* Footer Minimalis */}
      <footer className="border-t border-slate-200 bg-slate-50 py-6">
        <div className="mx-auto max-w-6xl px-4 text-center text-xs text-slate-500 sm:px-6">
          iLapor Tel-U — Layanan Pelaporan Kerusakan Fasilitas Kampus
        </div>
      </footer>
    </div>
  );
}
