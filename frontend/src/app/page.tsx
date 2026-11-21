"use client";

import { useCallback, useEffect, useState } from "react";

interface HealthResponse {
  status: string;
  service: string;
  env?: string;
  database?: string;
  storage?: string;
  upload_dir?: string;
  timestamp?: string;
}

export default function HomePage() {
  const [liveness, setLiveness] = useState<HealthResponse | null>(null);
  const [readiness, setReadiness] = useState<HealthResponse | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [loading, setLoading] = useState<boolean>(true);

  const checkBackendViaProxy = useCallback(async () => {
    setLoading(true);
    setErrorMsg(null);
    try {
      // Browser ALWAYS calls relative path /api/* (same-origin Next.js proxy)
      const [liveRes, readyRes] = await Promise.all([
        fetch("/api/v1/healthz", { cache: "no-store" }),
        fetch("/api/v1/readyz", { cache: "no-store" }),
      ]);

      const liveJson = (await liveRes.json()) as HealthResponse;
      setLiveness(liveJson);

      if (readyRes.ok) {
        const readyJson = (await readyRes.json()) as HealthResponse;
        setReadiness(readyJson);
      } else {
        const errJson = await readyRes.json().catch(() => null);
        setReadiness(null);
        setErrorMsg(
          errJson?.error?.message ||
            `Readiness check gagal dengan HTTP ${readyRes.status}`
        );
      }
    } catch (err) {
      setErrorMsg(
        err instanceof Error
          ? `Gagal menghubungi proxy /api: ${err.message}`
          : "Gagal menghubungi backend melalui proxy /api"
      );
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void checkBackendViaProxy();
  }, [checkBackendViaProxy]);

  return (
    <main className="mx-auto max-w-3xl px-6 py-12">
      <header className="mb-8 border-b border-slate-200 pb-6">
        <span className="inline-block rounded-full bg-blue-100 px-3 py-1 text-xs font-semibold text-blue-800">
          Phase 1 — Project Foundation
        </span>
        <h1 className="mt-3 text-3xl font-bold tracking-tight text-slate-900">
          Ilapor — Campus Facility Reporting System
        </h1>
        <p className="mt-2 text-sm text-slate-600">
          Fondasi Modular Monolith (Next.js Proxy + Go API + Go Worker +
          PostgreSQL + Shared Volume).
        </p>
      </header>

      <section className="rounded-xl border border-slate-200 bg-white p-6 shadow-sm">
        <div className="flex items-center justify-between">
          <div>
            <h2 className="text-lg font-semibold text-slate-900">
              Status Koneksi Proxy Backend (<code>/api/v1/*</code>)
            </h2>
            <p className="text-xs text-slate-500">
              Browser memanggil relative path <code>/api/v1/healthz</code> dan{" "}
              <code>/api/v1/readyz</code> tanpa mengakses port internal Docker.
            </p>
          </div>
          <button
            type="button"
            onClick={() => void checkBackendViaProxy()}
            disabled={loading}
            className="rounded-lg bg-slate-900 px-4 py-2 text-xs font-medium text-white hover:bg-slate-800 disabled:opacity-50"
          >
            {loading ? "Memeriksa..." : "Segarkan Status"}
          </button>
        </div>

        {errorMsg && (
          <div className="mt-4 rounded-lg border border-red-200 bg-red-50 p-3 text-xs text-red-700">
            {errorMsg}
          </div>
        )}

        <div className="mt-6 grid gap-4 sm:grid-cols-2">
          <div className="rounded-lg border border-slate-100 bg-slate-50 p-4">
            <div className="text-xs font-medium uppercase text-slate-500">
              API Liveness (/api/v1/healthz)
            </div>
            <div className="mt-2 text-base font-semibold text-slate-900">
              {liveness ? (
                <span className="text-emerald-700">
                  {liveness.status.toUpperCase()} ({liveness.service})
                </span>
              ) : loading ? (
                "Memuat..."
              ) : (
                <span className="text-red-600">Tidak Terhubung</span>
              )}
            </div>
            {liveness?.timestamp && (
              <div className="mt-1 text-xs text-slate-500">
                Waktu server: {liveness.timestamp}
              </div>
            )}
          </div>

          <div className="rounded-lg border border-slate-100 bg-slate-50 p-4">
            <div className="text-xs font-medium uppercase text-slate-500">
              Readiness DB & Storage (/api/v1/readyz)
            </div>
            <div className="mt-2 text-base font-semibold text-slate-900">
              {readiness ? (
                <span className="text-emerald-700">
                  {readiness.status.toUpperCase()}
                </span>
              ) : loading ? (
                "Memuat..."
              ) : (
                <span className="text-amber-700">Belum Siap</span>
              )}
            </div>
            {readiness && (
              <div className="mt-1 space-y-0.5 text-xs text-slate-600">
                <div>Database: {readiness.database}</div>
                <div>
                  Shared Storage: {readiness.storage} ({readiness.upload_dir})
                </div>
              </div>
            )}
          </div>
        </div>
      </section>
    </main>
  );
}
