import type { Metadata } from "next";
import "./globals.css";

export const metadata: Metadata = {
  title: "Ilapor — Campus Facility Reporting System",
  description: "Sistem Pelaporan Kerusakan Fasilitas Kampus Terintegrasi AI",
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
