import type { Metadata } from "next";
import "./globals.css";

export const metadata: Metadata = {
  title: "iLapor Tel-U — Layanan Pelaporan Fasilitas Kampus",
  description: "Layanan pelaporan kerusakan fasilitas kampus iLapor Tel-U.",
};

export default function RootLayout({
  children,
}: Readonly<{
  children: React.ReactNode;
}>) {
  return (
    <html lang="id">
      <body className="min-h-screen antialiased">{children}</body>
    </html>
  );
}
