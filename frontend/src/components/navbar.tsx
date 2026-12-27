"use client";

import React, { useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { api, AuthUser, IS_DEMO_MODE } from "@/lib/api";
import { setDemoRole } from "@/lib/demo-data";
import { BrandLogoMark } from "@/components/campus-visuals";
import { DemoModeBanner } from "@/components/demo-banner";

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
      badgeCls: "bg-blush text-crimson-dark border-crimson/40",
      home: "/reporter",
    },
    ADMIN: {
      name: "Admin Sarpras",
      badgeCls: "bg-stonewarm text-ink border-fieldline",
      home: "/admin",
    },
  };

  const roleInfo = roleLabels[activeRole];

  return (
    <>
      <DemoModeBanner />
      <header className="sticky top-0 z-30 border-b border-line bg-canvas/95 backdrop-blur">
        <div className="mx-auto flex max-w-7xl items-center justify-between gap-3 px-4 py-2.5 sm:px-6">
          <div className="flex min-w-0 items-center gap-2.5">
            <Link
              href="/"
              className="inline-flex min-h-[44px] items-center gap-2.5 rounded-xl px-1 text-base font-extrabold tracking-tight text-ink sm:text-lg"
            >
              <BrandLogoMark size="md" />
              <span className="truncate">iLapor Tel-U</span>
            </Link>
            <span
              className={`hidden items-center rounded-lg border px-2 py-0.5 text-xs font-semibold sm:inline-flex ${roleInfo.badgeCls}`}
            >
              {roleInfo.name}
            </span>
          </div>

          <nav aria-label="Akun pengguna" className="flex items-center gap-2.5">
            <div className="hidden text-right md:block">
              <div className="max-w-[180px] truncate text-xs font-bold text-ink">
                {user.full_name}
              </div>
              <div className="max-w-[180px] truncate text-[11px] text-muted">
                {user.email}
              </div>
            </div>

            {IS_DEMO_MODE ? (
              <button
                type="button"
                onClick={() => {
                  const nextRole = activeRole === "ADMIN" ? "REPORTER" : "ADMIN";
                  setDemoRole(nextRole);
                  router.push(nextRole === "ADMIN" ? "/admin" : "/reporter");
                }}
                className="inline-flex min-h-[44px] items-center justify-center rounded-xl border border-crimson bg-blush px-3.5 py-2 text-xs font-bold text-crimson-dark transition-colors hover:bg-crimson hover:text-white"
              >
                {activeRole === "ADMIN" ? "Lihat Pelapor" : "Lihat Admin"}
              </button>
            ) : (
              <button
                type="button"
                onClick={() => void handleLogout()}
                disabled={loggingOut}
                className="inline-flex min-h-[44px] items-center justify-center rounded-xl border border-fieldline bg-white px-3.5 py-2 text-xs font-semibold text-ink transition-colors hover:bg-stonewarm active:bg-line disabled:opacity-50"
              >
                {loggingOut ? "Keluar..." : "Keluar"}
              </button>
            )}
          </nav>
        </div>
      </header>
    </>
  );
}
