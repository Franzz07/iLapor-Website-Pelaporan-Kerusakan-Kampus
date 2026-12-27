"use client";

import React, { useEffect, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { api, AuthUser, IS_DEMO_MODE } from "@/lib/api";
import { setDemoRole } from "@/lib/demo-data";
import { BrandLogoMark, CrimsonArcsBackdrop } from "@/components/campus-visuals";
import { DemoModeBanner } from "@/components/demo-banner";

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
    if (IS_DEMO_MODE) {
      setDemoRole("REPORTER");
      router.push("/reporter");
      return;
    }
    if (user?.role === "ADMIN") {
      router.push("/admin");
    } else if (user?.role === "REPORTER") {
      router.push("/reporter");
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
    <div className="flex min-h-screen flex-col bg-canvas text-ink">
      <DemoModeBanner />
      {/* Header Navigasi */}
      <header className="sticky top-0 z-30 border-b border-line bg-canvas/95 backdrop-blur">
        <div className="mx-auto flex max-w-6xl items-center justify-between gap-3 px-4 py-2.5 sm:px-6">
          <Link
            href="/"
            className="inline-flex min-h-[44px] items-center gap-2.5 rounded-xl px-1 text-base font-extrabold tracking-tight text-ink sm:text-lg"
          >
            <BrandLogoMark size="md" />
            <span>iLapor Tel-U</span>
          </Link>

          <nav aria-label="Navigasi utama" className="flex items-center gap-2.5">
            {IS_DEMO_MODE ? (
              <>
                <button
                  type="button"
                  onClick={() => {
                    setDemoRole("REPORTER");
                    router.push("/reporter");
                  }}
                  className="inline-flex min-h-[44px] items-center rounded-xl border border-fieldline bg-white px-4 py-2 text-xs font-bold text-ink transition-colors hover:bg-stonewarm sm:text-sm"
                >
                  Pratinjau Pelapor
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setDemoRole("ADMIN");
                    router.push("/admin");
                  }}
                  className="inline-flex min-h-[44px] items-center rounded-xl bg-crimson px-4 py-2 text-xs font-bold text-white transition-colors hover:bg-crimson-dark sm:text-sm"
                >
                  Pratinjau Admin
                </button>
              </>
            ) : user ? (
              <>
                <span className="hidden max-w-[160px] truncate text-xs font-semibold text-muted sm:inline">
                  {user.full_name}
                </span>
                <Link
                  href={user.role === "ADMIN" ? "/admin" : "/reporter"}
                  className="inline-flex min-h-[44px] items-center rounded-xl bg-crimson px-4 py-2 text-xs font-bold text-white transition-colors hover:bg-crimson-dark sm:text-sm"
                >
                  {user.role === "ADMIN" ? "Dashboard Admin" : "Dashboard Pelapor"}
                </Link>
                <button
                  type="button"
                  onClick={() => void handleLogout()}
                  disabled={loggingOut}
                  className="inline-flex min-h-[44px] items-center rounded-xl border border-fieldline bg-white px-3.5 py-2 text-xs font-semibold text-ink transition-colors hover:bg-stonewarm disabled:opacity-50 sm:text-sm"
                >
                  {loggingOut ? "Keluar..." : "Keluar"}
                </button>
              </>
            ) : (
              <>
                <Link
                  href="/login"
                  className="inline-flex min-h-[44px] items-center rounded-xl border border-fieldline bg-white px-4 py-2 text-xs font-bold text-ink transition-colors hover:bg-stonewarm sm:text-sm"
                >
                  Masuk
                </Link>
                <Link
                  href="/register"
                  className="inline-flex min-h-[44px] items-center rounded-xl bg-crimson px-4 py-2 text-xs font-bold text-white transition-colors hover:bg-crimson-dark sm:text-sm"
                >
                  Daftar
                </Link>
              </>
            )}
          </nav>
        </div>
      </header>

      <main id="konten-utama" className="flex-1">
        {/* Section 1: Hero Banner dengan satu tombol utama "Buat Laporan" berukuran besar */}
        <section className="mx-auto max-w-6xl px-4 pb-8 pt-6 sm:px-6 sm:pb-12 sm:pt-9">
          <div className="on-crimson relative overflow-hidden rounded-3xl border border-crimson-dark bg-crimson-dark shadow-sm">
            <CrimsonArcsBackdrop />

            <div className="relative grid items-center gap-7 p-6 sm:p-9 md:grid-cols-12 lg:gap-10 lg:p-11">
              <div className="md:col-span-7">
                <h1 className="text-[clamp(1.85rem,3.8vw,2.9rem)] font-extrabold leading-[1.15] tracking-tight text-white">
                  Laporkan Kerusakan Fasilitas Kampus dengan Cepat
                </h1>
                <p className="mt-3.5 max-w-xl text-sm leading-relaxed text-canvas sm:text-base">
                  Temukan fasilitas kampus yang rusak? Laporkan melalui iLapor Tel-U dan pantau
                  perkembangan perbaikannya hingga selesai.
                </p>

                <div className="mt-7 flex flex-wrap items-center gap-3">
                  <button
                    type="button"
                    onClick={handleCreateReportClick}
                    className="inline-flex min-h-[56px] w-full items-center justify-center gap-3 rounded-2xl bg-canvas px-8 py-4 text-base font-extrabold text-ink shadow-sm transition-colors hover:bg-cream active:bg-stonewarm sm:min-h-[60px] sm:w-auto sm:px-10 sm:text-lg"
                  >
                    <svg
                      className="h-5 w-5 shrink-0 text-crimson sm:h-6 sm:w-6"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth={2.2}
                      aria-hidden="true"
                    >
                      <path
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        d="M12 4.5v15m7.5-7.5h-15"
                      />
                    </svg>
                    <span>Buat Laporan</span>
                  </button>

                  {IS_DEMO_MODE && (
                    <button
                      type="button"
                      onClick={() => {
                        setDemoRole("ADMIN");
                        router.push("/admin");
                      }}
                      className="inline-flex min-h-[56px] w-full items-center justify-center rounded-2xl border border-canvas/70 bg-crimson-deep/70 px-6 py-4 text-sm font-extrabold text-white transition-colors hover:bg-crimson-deep sm:min-h-[60px] sm:w-auto sm:text-base"
                    >
                      Pratinjau Dashboard Admin
                    </button>
                  )}
                </div>
              </div>

              <div className="md:col-span-5">
                <div className="overflow-hidden rounded-2xl border-2 border-white/30 bg-white p-4 shadow-sm sm:p-5">
                  {/* eslint-disable-next-line @next/next/no-img-element */}
                  <img
                    src="/images/logo-ilapor.webp"
                    alt="Logo resmi iLapor: Laporkan Kerusakan Fasilitas Kampus dengan Mudah"
                    width={960}
                    height={640}
                    fetchPriority="high"
                    className="aspect-[3/2] w-full object-contain"
                  />
                </div>
              </div>
            </div>
          </div>
        </section>

        {/* Section 2: Bagaimana Cara Membuat Laporan? */}
        <section className="mx-auto max-w-6xl px-4 pb-14 pt-2 sm:px-6 sm:pb-20 sm:pt-4">
          <div className="rounded-3xl border border-crimson/25 bg-blush p-6 sm:p-8 lg:p-10">
            <h2 className="text-[clamp(1.3rem,2.5vw,1.75rem)] font-extrabold tracking-tight text-ink">
              Bagaimana Cara Membuat Laporan?
            </h2>

            <ol className="mt-6 grid gap-4 sm:grid-cols-2 lg:grid-cols-3 lg:gap-6">
              <li className="flex flex-col rounded-2xl border border-crimson/15 bg-white p-5">
                <div className="flex items-center gap-3">
                  <span className="inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-xl bg-crimson text-white">
                    <svg
                      className="h-5 w-5"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth={2}
                      aria-hidden="true"
                    >
                      <path
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        d="M15.75 6a3.75 3.75 0 1 1-7.5 0 3.75 3.75 0 0 1 7.5 0ZM4.501 20.118a7.5 7.5 0 0 1 14.998 0A17.933 17.933 0 0 1 12 21.75c-2.676 0-5.216-.584-7.499-1.632Z"
                      />
                    </svg>
                  </span>
                  <span className="text-xs font-extrabold text-crimson-dark">Langkah 1</span>
                </div>
                <h3 className="mt-4 text-base font-extrabold text-ink">Masuk ke iLapor</h3>
                <p className="mt-1.5 text-sm leading-relaxed text-muted">
                  Daftar jika belum punya akun, lalu masuk menggunakan email dan password.
                </p>
              </li>

              <li className="flex flex-col rounded-2xl border border-crimson/15 bg-white p-5">
                <div className="flex items-center gap-3">
                  <span className="inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-xl bg-crimson text-white">
                    <svg
                      className="h-5 w-5"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth={2}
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
                        d="M16.5 12.75a4.5 4.5 0 1 1-9 0 4.5 4.5 0 0 1 9 0Z"
                      />
                    </svg>
                  </span>
                  <span className="text-xs font-extrabold text-crimson-dark">Langkah 2</span>
                </div>
                <h3 className="mt-4 text-base font-extrabold text-ink">
                  Buat laporan kerusakan
                </h3>
                <p className="mt-1.5 text-sm leading-relaxed text-muted">
                  Pilih area kerusakan, isi keterangan singkat, lalu unggah bukti foto atau video.
                </p>
              </li>

              <li className="flex flex-col rounded-2xl border border-crimson/15 bg-white p-5 sm:col-span-2 lg:col-span-1">
                <div className="flex items-center gap-3">
                  <span className="inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-xl bg-crimson text-white">
                    <svg
                      className="h-5 w-5"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth={2}
                      aria-hidden="true"
                    >
                      <path
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        d="M9 12.75 11.25 15 15 9.75M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z"
                      />
                    </svg>
                  </span>
                  <span className="text-xs font-extrabold text-crimson-dark">Langkah 3</span>
                </div>
                <h3 className="mt-4 text-base font-extrabold text-ink">
                  Pantau perkembangan laporan
                </h3>
                <p className="mt-1.5 text-sm leading-relaxed text-muted">
                  Cek progres penanganan teknisi di dashboard hingga perbaikan selesai.
                </p>
              </li>
            </ol>
          </div>
        </section>
      </main>

      <footer className="border-t border-line bg-stonewarm/50 py-5">
        <div className="mx-auto max-w-6xl px-4 text-center text-xs font-medium text-muted sm:px-6">
          iLapor Tel-U · Layanan Pelaporan Kerusakan Fasilitas Kampus
        </div>
      </footer>
    </div>
  );
}
