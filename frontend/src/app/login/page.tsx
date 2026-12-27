"use client";

import React, { useEffect, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { api, ApiError, IS_DEMO_MODE, isBackendUnavailableError, UserRole } from "@/lib/api";
import { setDemoRole } from "@/lib/demo-data";
import { AuthWaveDivider, BrandLogoMark } from "@/components/campus-visuals";
import { DemoModeBanner } from "@/components/demo-banner";

function roleHomePath(role: UserRole, nextCategory: string | null): string | null {
  switch (role) {
    case "ADMIN":
      return "/admin";
    case "REPORTER":
      if (nextCategory === "CLASSROOM" || nextCategory === "PUBLIC_INFRASTRUCTURE") {
        return `/reporter?category=${nextCategory}`;
      }
      return "/reporter";
    default:
      return null;
  }
}

export default function LoginPage() {
  const router = useRouter();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [nextCategory, setNextCategory] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [checkingSession, setCheckingSession] = useState(!IS_DEMO_MODE);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [backendOfflineMsg, setBackendOfflineMsg] = useState<string | null>(null);

  useEffect(() => {
    if (typeof window !== "undefined") {
      const cat = new URLSearchParams(window.location.search).get("category");
      if (cat === "CLASSROOM" || cat === "PUBLIC_INFRASTRUCTURE") {
        setNextCategory(cat);
      }
    }
  }, []);

  useEffect(() => {
    if (IS_DEMO_MODE) {
      setCheckingSession(false);
      return;
    }

    let active = true;
    const cat =
      typeof window !== "undefined"
        ? new URLSearchParams(window.location.search).get("category")
        : null;

    api
      .getMe()
      .then(async (user) => {
        if (!active) return;
        const target = roleHomePath(user.role, cat);
        if (target) {
          router.replace(target);
        } else {
          await api.logout().catch(() => null);
          setCheckingSession(false);
        }
      })
      .catch((err) => {
        if (!active) return;
        if (isBackendUnavailableError(err)) {
          setBackendOfflineMsg(
            err instanceof Error
              ? err.message
              : "Server backend sedang tidak aktif. Jalankan backend lokal untuk login."
          );
        }
        setCheckingSession(false);
      });
    return () => {
      active = false;
    };
  }, [router]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoading(true);
    setErrorMsg(null);
    try {
      const user = await api.login(email.trim(), password);
      const target = roleHomePath(user.role, nextCategory);
      if (!target) {
        await api.logout().catch(() => null);
        setErrorMsg(
          "Akun Teknisi tidak menggunakan website. Gunakan Telegram Bot untuk menerima dan memperbarui tugas."
        );
        return;
      }
      router.replace(target);
    } catch (err) {
      if (err instanceof ApiError) {
        setErrorMsg(err.message);
      } else {
        setErrorMsg("Gagal masuk. Periksa koneksi jaringan Anda lalu coba lagi.");
      }
    } finally {
      setLoading(false);
    }
  };

  if (checkingSession) {
    return (
      <main
        id="konten-utama"
        className="flex min-h-screen items-center justify-center bg-canvas p-6"
      >
        <div className="rounded-2xl border border-line bg-white px-6 py-4 text-sm font-medium text-muted shadow-sm">
          Memeriksa sesi akun...
        </div>
      </main>
    );
  }

  return (
    <div className="flex min-h-screen flex-col bg-canvas">
      <DemoModeBanner />
      <header className="mx-auto flex w-full max-w-5xl items-center justify-between px-4 py-3 sm:px-6">
        <Link
          href="/"
          className="inline-flex min-h-[44px] items-center gap-2 rounded-xl px-2 text-sm font-bold text-ink transition-colors hover:bg-stonewarm"
        >
          <svg
            className="h-4 w-4"
            viewBox="0 0 20 20"
            fill="currentColor"
            aria-hidden="true"
          >
            <path
              fillRule="evenodd"
              d="M17 10a.75.75 0 0 1-.75.75H5.612l4.158 3.96a.75.75 0 1 1-1.04 1.08l-5.5-5.25a.75.75 0 0 1 0-1.08l5.5-5.25a.75.75 0 1 1 1.04 1.08L5.612 9.25H16.25A.75.75 0 0 1 17 10Z"
              clipRule="evenodd"
            />
          </svg>
          <span>Beranda</span>
        </Link>

        <Link
          href="/register"
          className="inline-flex min-h-[44px] items-center rounded-xl border border-fieldline bg-white px-4 py-2 text-xs font-bold text-ink transition-colors hover:bg-stonewarm sm:text-sm"
        >
          Daftar Akun
        </Link>
      </header>

      <main
        id="konten-utama"
        className="flex flex-1 items-center justify-center px-4 pb-10 pt-2 sm:px-6"
      >
        <div className="w-full max-w-md overflow-hidden rounded-3xl border border-line bg-white shadow-sm">
          {/* Upper Light Brand Area (matching referensi web ui.jpg Login screen) */}
          <div className="flex flex-col items-center px-6 pb-3 pt-8 text-center sm:px-8">
            <BrandLogoMark size="lg" />
            <span className="mt-3 text-xl font-extrabold tracking-tight text-ink">
              iLapor Tel-U
            </span>
            <p className="mt-1 text-xs text-muted">
              Pelaporan kerusakan fasilitas kampus
            </p>
          </div>

          <AuthWaveDivider />

          {/* Lower Crimson Form Sheet */}
          <div className="on-crimson bg-crimson px-6 pb-8 pt-3 text-white sm:px-8">
            <h1 className="text-xl font-extrabold tracking-tight text-white">Masuk</h1>

            {backendOfflineMsg && (
              <div
                role="status"
                className="mt-4 rounded-xl border border-[#F59E0B] bg-[#FEF3C7] px-3.5 py-2.5 text-xs font-semibold text-[#78350F]"
              >
                {backendOfflineMsg}
              </div>
            )}

            {IS_DEMO_MODE && (
              <div className="mt-4 rounded-xl border border-white/30 bg-white/15 p-3 text-xs text-white">
                <p className="font-semibold leading-relaxed">
                  Mode pratinjau aktif. Anda bisa langsung membuka tampilan dashboard dengan data
                  contoh tanpa login server:
                </p>
                <div className="mt-2.5 grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <button
                    type="button"
                    onClick={() => {
                      setDemoRole("REPORTER");
                      router.push(
                        nextCategory
                          ? `/reporter?category=${encodeURIComponent(nextCategory)}`
                          : "/reporter"
                      );
                    }}
                    className="min-h-[44px] rounded-xl bg-cream px-3 py-2 text-xs font-extrabold text-ink transition-colors hover:bg-white"
                  >
                    Pratinjau Pelapor
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setDemoRole("ADMIN");
                      router.push("/admin");
                    }}
                    className="min-h-[44px] rounded-xl bg-ink px-3 py-2 text-xs font-extrabold text-white transition-colors hover:bg-black"
                  >
                    Pratinjau Admin
                  </button>
                </div>
              </div>
            )}

            {errorMsg && (
              <div
                role="alert"
                className="mt-4 rounded-xl border border-white/40 bg-blush px-3.5 py-2.5 text-xs font-semibold text-crimson-dark"
              >
                {errorMsg}
              </div>
            )}

            <form onSubmit={(e) => void handleSubmit(e)} className="mt-4 space-y-4">
              <div>
                <label htmlFor="email" className="block text-xs font-bold text-white">
                  Email
                </label>
                <input
                  id="email"
                  name="email"
                  type="email"
                  required
                  autoComplete="email"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  placeholder="nama@telkomuniversity.ac.id"
                  className="mt-1.5 block min-h-[46px] w-full rounded-xl border border-fieldline bg-cream px-3.5 py-2.5 text-sm text-ink placeholder:text-muted focus:border-ink focus:bg-white focus:outline-none"
                />
              </div>

              <div>
                <label htmlFor="password" className="block text-xs font-bold text-white">
                  Password
                </label>
                <div className="relative mt-1.5">
                  <input
                    id="password"
                    name="password"
                    type={showPassword ? "text" : "password"}
                    required
                    autoComplete="current-password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder="Masukkan password"
                    className="block min-h-[46px] w-full rounded-xl border border-fieldline bg-cream py-2.5 pl-3.5 pr-12 text-sm text-ink placeholder:text-muted focus:border-ink focus:bg-white focus:outline-none"
                  />
                  <button
                    type="button"
                    onClick={() => setShowPassword((prev) => !prev)}
                    aria-label={showPassword ? "Sembunyikan password" : "Tampilkan password"}
                    className="absolute right-1 top-1/2 inline-flex h-10 w-10 -translate-y-1/2 items-center justify-center rounded-lg text-ink transition-colors hover:bg-stonewarm"
                  >
                    {showPassword ? (
                      <svg
                        className="h-5 w-5"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth={1.9}
                        aria-hidden="true"
                      >
                        <path
                          strokeLinecap="round"
                          strokeLinejoin="round"
                          d="M3.98 8.223A10.477 10.477 0 0 0 1.934 12C3.226 16.338 7.244 19.5 12 19.5c.993 0 1.953-.138 2.863-.395M6.228 6.228A10.451 10.451 0 0 1 12 4.5c4.756 0 8.773 3.162 10.065 7.498a10.522 10.522 0 0 1-4.293 5.774M6.228 6.228 3 3m3.228 3.228 3.65 3.65m7.894 7.894L21 21m-3.228-3.228-3.65-3.65m0 0a3 3 0 1 0-4.243-4.243m4.242 4.242L9.88 9.88"
                        />
                      </svg>
                    ) : (
                      <svg
                        className="h-5 w-5"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth={1.9}
                        aria-hidden="true"
                      >
                        <path
                          strokeLinecap="round"
                          strokeLinejoin="round"
                          d="M2.036 12.322a1.012 1.012 0 0 1 0-.639C3.423 7.51 7.36 4.5 12 4.5c4.638 0 8.573 3.007 9.963 7.178.07.207.07.431 0 .639C20.577 16.49 16.64 19.5 12 19.5c-4.638 0-8.573-3.007-9.963-7.178Z"
                        />
                        <path
                          strokeLinecap="round"
                          strokeLinejoin="round"
                          d="M15 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z"
                        />
                      </svg>
                    )}
                  </button>
                </div>
              </div>

              <button
                type="submit"
                disabled={loading}
                className="min-h-[48px] w-full rounded-xl bg-ink px-4 py-3 text-sm font-bold text-white transition-colors hover:bg-black active:bg-ink/90 disabled:opacity-50"
              >
                {loading ? "Memproses..." : "Masuk"}
              </button>
            </form>

            <div className="mt-6 flex flex-wrap items-center justify-center gap-2.5 border-t border-white/20 pt-5 text-xs text-white">
              <span>Belum punya akun?</span>
              <Link
                href={
                  nextCategory
                    ? `/register?category=${encodeURIComponent(nextCategory)}`
                    : "/register"
                }
                className="inline-flex min-h-[40px] items-center rounded-xl bg-cream px-3.5 py-1.5 font-bold text-ink transition-colors hover:bg-white"
              >
                Daftar di sini
              </Link>
            </div>
          </div>
        </div>
      </main>
    </div>
  );
}
