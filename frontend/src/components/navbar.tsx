"use client";

import React, { useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { api, AuthUser } from "@/lib/api";

export type WebUserRole = "REPORTER" | "ADMIN";

export function TopNavbar({
  user,
  activeRole,
}: {
  user: AuthUser;
  activeRole: WebUserRole;
}) {
  const router = useRouter();
  const [loggingOut, setLoggingOut] = useState(false);

  const handleLogout = async () => {
    setLoggingOut(true);
    try {
      await api.logout();
    } catch {
      // ignore error on logout
    } finally {
      router.replace("/login");
    }
  };

  const roleLabels: Record<WebUserRole, { name: string; badgeCls: string; home: string }> = {
    REPORTER: {
      name: "Pelapor",
      badgeCls: "bg-emerald-50 text-emerald-800 border-emerald-200",
      home: "/reporter",
    },
    ADMIN: {
      name: "Admin Sarpras",
      badgeCls: "bg-indigo-50 text-indigo-800 border-indigo-200",
      home: "/admin",
    },
  };

  const roleInfo = roleLabels[activeRole];

  return (
    <header className="sticky top-0 z-30 border-b border-slate-200 bg-white/95 backdrop-blur">
      <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-3 px-4 py-3.5 sm:px-6">
        <div className="flex items-center gap-3">
          <Link
            href={roleInfo.home}
            className="flex items-center gap-2.5 text-lg font-bold tracking-tight text-slate-900"
          >
            <span className="inline-flex h-8 w-8 items-center justify-center rounded-lg bg-slate-900 text-sm font-bold text-white">
              iL
            </span>
            <span>iLapor Tel-U</span>
          </Link>
          <span
            className={`inline-flex items-center rounded-full border px-2.5 py-0.5 text-xs font-semibold ${roleInfo.badgeCls}`}
          >
            {roleInfo.name}
          </span>
        </div>

        <div className="flex items-center gap-3 text-xs sm:text-sm">
          <Link
            href={roleInfo.home}
            className="hidden rounded-lg px-3 py-1.5 text-xs font-semibold text-slate-700 hover:bg-slate-100 sm:inline-block"
          >
            Dashboard
          </Link>
          <div className="hidden text-right sm:block">
            <div className="font-semibold text-slate-900">{user.full_name}</div>
            <div className="text-xs text-slate-500">{user.email}</div>
          </div>
          <button
            type="button"
            onClick={() => void handleLogout()}
            disabled={loggingOut}
            className="rounded-lg border border-slate-300 bg-white px-3.5 py-1.5 text-xs font-semibold text-slate-700 hover:bg-slate-100 disabled:opacity-50"
          >
            {loggingOut ? "Keluar..." : "Keluar"}
          </button>
        </div>
      </div>
    </header>
  );
}
