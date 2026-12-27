"use client";

import React, { useEffect, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { api, ApiError, IS_DEMO_MODE } from "@/lib/api";
import { AuthWaveDivider, BrandLogoMark } from "@/components/campus-visuals";
import { DemoModeBanner } from "@/components/demo-banner";

export default function RegisterPage() {
  const router = useRouter();
  const [fullName, setFullName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [nextCategory, setNextCategory] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  useEffect(() => {
    if (typeof window !== "undefined") {
      const cat = new URLSearchParams(window.location.search).get("category");
      if (cat === "CLASSROOM" || cat === "PUBLIC_INFRASTRUCTURE") {
        setNextCategory(cat);
      }
    }
  }, []);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoading(true);
    setErrorMsg(null);
    try {
      await api.register(fullName.trim(), email.trim(), password);
      await api.login(email.trim(), password);
      if (nextCategory === "CLASSROOM" || nextCategory === "PUBLIC_INFRASTRUCTURE") {
        router.replace(`/reporter?category=${nextCategory}`);
      } else {
        router.replace("/reporter");
      }
    } catch (err) {
      if (err instanceof ApiError) {
        const detailStr =
          err.details.length > 0
            ? " (" + err.details.map((d) => `${d.field}: ${d.message}`).join(", ") + ")"
            : "";
        setErrorMsg(err.message + detailStr);
      } else {
        setErrorMsg("Gagal mendaftarkan akun. Periksa koneksi jaringan Anda.");
      }
    } finally {
      setLoading(false);
    }
  };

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
          href="/login"
          className="inline-flex min-h-[44px] items-center rounded-xl border border-fieldline bg-white px-4 py-2 text-xs font-bold text-ink transition-colors hover:bg-stonewarm sm:text-sm"
        >
          Masuk
        </Link>
      </header>

      <main
        id="konten-utama"
        className="flex flex-1 items-center justify-center px-4 pb-10 pt-2 sm:px-6"
      >
        <div className="w-full max-w-md overflow-hidden rounded-3xl border border-line bg-white shadow-sm">
          {/* Upper Light Brand Area (matching referensi web ui.jpg Sign up screen) */}
          <div className="flex flex-col items-center px-6 pb-3 pt-8 text-center sm:px-8">
            <BrandLogoMark size="lg" />
            <span className="mt-3 text-xl font-extrabold tracking-tight text-ink">
              iLapor Tel-U
            </span>
            <p className="mt-1 text-xs text-muted">
              Buat akun pelapor civitas akademika
            </p>
          </div>

          <AuthWaveDivider />

          {/* Lower Crimson Sign Up Sheet */}
          <div className="on-crimson bg-crimson px-6 pb-8 pt-3 text-white sm:px-8">
            <h1 className="text-xl font-extrabold tracking-tight text-white">
              Daftar Akun
            </h1>

            {IS_DEMO_MODE && (
              <p className="mt-3 rounded-xl border border-white/30 bg-white/15 px-3 py-2 text-xs font-medium text-white">
                Mode pratinjau: pendaftaran di bawah hanya simulasi sementara di browser dan tidak
                membuat akun di database server.
              </p>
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
                <label htmlFor="full_name" className="block text-xs font-bold text-white">
                  Nama Lengkap
                </label>
                <input
                  id="full_name"
                  name="full_name"
                  type="text"
                  required
                  minLength={1}
                  maxLength={120}
                  autoComplete="name"
                  value={fullName}
                  onChange={(e) => setFullName(e.target.value)}
                  placeholder="Ketik nama lengkap Anda"
                  className="mt-1.5 block min-h-[46px] w-full rounded-xl border border-fieldline bg-cream px-3.5 py-2.5 text-sm text-ink placeholder:text-muted focus:border-ink focus:bg-white focus:outline-none"
                />
              </div>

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
                  Password (minimal 8 karakter)
                </label>
                <div className="relative mt-1.5">
                  <input
                    id="password"
                    name="password"
                    type={showPassword ? "text" : "password"}
                    required
                    minLength={8}
                    maxLength={72}
                    autoComplete="new-password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder="Minimal 8 karakter"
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
                {loading ? "Mendaftarkan..." : "Daftar & Masuk"}
              </button>
            </form>

            <div className="mt-6 flex flex-wrap items-center justify-center gap-2.5 border-t border-white/20 pt-5 text-xs text-white">
              <span>Sudah punya akun?</span>
              <Link
                href={
                  nextCategory
                    ? `/login?category=${encodeURIComponent(nextCategory)}`
                    : "/login"
                }
                className="inline-flex min-h-[40px] items-center rounded-xl bg-cream px-3.5 py-1.5 font-bold text-ink transition-colors hover:bg-white"
              >
                Masuk
              </Link>
            </div>
          </div>
        </div>
      </main>
    </div>
  );
}
