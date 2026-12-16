"use client";

import React from "react";

export function BrandLogoMark({
  size = "md",
}: {
  size?: "sm" | "md" | "lg";
  inverted?: boolean;
}) {
  const boxCls =
    size === "lg"
      ? "h-14 w-14 rounded-2xl"
      : size === "sm"
        ? "h-8 w-8 rounded-lg"
        : "h-10 w-10 rounded-xl";

  return (
    <span
      className={`inline-flex shrink-0 items-center justify-center overflow-hidden bg-crimson-dark shadow-sm ${boxCls}`}
      aria-hidden="true"
    >
      {/* eslint-disable-next-line @next/next/no-img-element */}
      <img
        src="/images/logo-il.webp"
        alt=""
        width={160}
        height={165}
        fetchPriority="high"
        className="h-full w-full scale-105 object-cover"
      />
    </span>
  );
}

/**
 * Layered crimson arcs derived from `referensi warna.jpg`.
 * Kept on the right side so text on the left always sits over solid #6E0F13/#8A151B (>= 7.98:1 contrast).
 */
export function CrimsonArcsBackdrop() {
  return (
    <svg
      className="pointer-events-none absolute inset-0 h-full w-full"
      viewBox="0 0 800 420"
      preserveAspectRatio="xMaxYMid slice"
      aria-hidden="true"
    >
      <rect width="800" height="420" fill="#7A1216" />
      <path d="M0,260 Q220,390 470,320 L470,420 L0,420 Z" fill="#6E0F13" />
      <circle cx="690" cy="290" r="290" fill="#9E1B20" />
      <circle cx="745" cy="335" r="210" fill="#B52329" />
      <circle cx="785" cy="375" r="130" fill="#6E0F13" />
    </svg>
  );
}

/**
 * Organic S-wave transition between the light brand header and crimson form sheet
 * matching the Login & Sign Up screens in `referensi web ui.jpg`.
 */
export function AuthWaveDivider() {
  return (
    <svg
      className="block h-10 w-full text-crimson sm:h-12"
      viewBox="0 0 480 56"
      preserveAspectRatio="none"
      aria-hidden="true"
    >
      <path
        d="M0,38 C135,58 295,-8 480,14 L480,56 L0,56 Z"
        fill="currentColor"
      />
    </svg>
  );
}

/**
 * Architectural campus & facility silhouette banner for the report creation card,
 * adapting the silhouette header sheet from `referensi web ui.jpg` to Tel-U campus facilities.
 */
export function CampusHeaderSilhouette() {
  return (
    <svg
      className="h-20 w-36 shrink-0 text-ink/85 sm:h-24 sm:w-44"
      viewBox="0 0 220 110"
      fill="none"
      aria-hidden="true"
    >
      {/* Campus tower & lecture building */}
      <path
        d="M24 98V42L56 26L88 42V98H24Z"
        fill="currentColor"
        fillOpacity="0.28"
      />
      <path
        d="M32 98V48L56 36L80 48V98"
        stroke="#FAF7F4"
        strokeWidth="2.2"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <rect x="43" y="54" width="9" height="10" rx="1.5" fill="#FAF7F4" fillOpacity="0.9" />
      <rect x="60" y="54" width="9" height="10" rx="1.5" fill="#FAF7F4" fillOpacity="0.9" />
      <rect x="43" y="70" width="9" height="10" rx="1.5" fill="#FAF7F4" fillOpacity="0.9" />
      <rect x="60" y="70" width="9" height="10" rx="1.5" fill="#FAF7F4" fillOpacity="0.9" />

      {/* Ceiling projector silhouette */}
      <line x1="126" y1="18" x2="126" y2="34" stroke="#FAF7F4" strokeWidth="2.2" />
      <rect
        x="104"
        y="34"
        width="44"
        height="18"
        rx="5"
        fill="#1C1917"
        stroke="#FAF7F4"
        strokeWidth="2"
      />
      <circle cx="136" cy="43" r="4.5" fill="#FBE9E9" />
      <line x1="111" y1="43" x2="122" y2="43" stroke="#FAF7F4" strokeWidth="2" strokeLinecap="round" />

      {/* Corridor lamp post */}
      <path
        d="M178 98V36C178 29 184 25 191 25H197"
        stroke="#FAF7F4"
        strokeWidth="2.4"
        strokeLinecap="round"
      />
      <path d="M189 25L203 33H185L189 25Z" fill="#FAF7F4" />

      {/* Ground baseline */}
      <line x1="14" y1="98" x2="208" y2="98" stroke="#FAF7F4" strokeOpacity="0.55" strokeWidth="2" strokeLinecap="round" />
    </svg>
  );
}
