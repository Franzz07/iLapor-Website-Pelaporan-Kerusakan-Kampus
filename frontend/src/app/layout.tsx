import type { Metadata } from "next";
import "./globals.css";

export const metadata: Metadata = {
  title: "iLapor Tel-U: Layanan Pelaporan Fasilitas Kampus",
  description:
    "Laporkan kerusakan ruang kelas dan infrastruktur kampus Telkom University dengan foto atau video.",
  icons: {
    icon: "/images/logo-il.webp",
  },
};

export default function RootLayout({
  children,
}: Readonly<{
  children: React.ReactNode;
}>) {
  return (
    <html lang="id">
      <body className="min-h-screen bg-canvas text-ink antialiased">
        <a
          href="#konten-utama"
          className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-50 focus:rounded-xl focus:bg-ink focus:px-4 focus:py-2.5 focus:text-sm focus:font-semibold focus:text-white"
        >
          Lewati ke konten utama
        </a>
        {children}
      </body>
    </html>
  );
}
