# DESIGN.md — iLapor Tel-U Design System

## Design Read

> Reading this as: Campus facility reporting web app & admin triage portal for Telkom University students, lecturers, and staff, in a warm organic-curved crimson & ivory mobile-first card language, dial **ENERGY 2 / RHYTHM 2 / MOTION 1**.

## Three Dials

- **ENERGY: 2 (Balanced)** — Warm Tel-U crimson curved surfaces and editorial campus illustrations give immediate institutional warmth without visual noise during urgent reporting.
- **RHYTHM: 2 (Consistent with purposeful breaks)** — Landing page alternates an asymmetric curved crimson hero banner, a two-card visual category picker, and a dual-tone workflow strip; app screens switch cleanly between curved header forms and thumbnail-backed report lists.
- **MOTION: 1 (Hover & focus states only)** — Subtle state transitions on interactive controls (`transition-colors`), zero endless loops/pulses, and full respect for `prefers-reduced-motion: reduce`.

## Palette (Derived from `referensi warna.jpg`)

Core neutrals + single brand crimson family (complies with R-29: 2 core neutrals + 1 brand accent):

| Role | Token / Hex | Verified Contrast | Purpose |
|---|---|---|---|
| Canvas Base | `#FAF7F4` (Warm Ivory) | `#1C1917` text = **16.39:1** | Replaces sterile cold grey with warm paper-ivory ground from `referensi warna.jpg`. |
| Surface Card | `#FFFFFF` / `#F6F1EB` (Cream Input) | `#1C1917` text = **17.49:1** / **15.57:1** | Separates interactive cards and form fields inside crimson or ivory containers (`referensi web ui.jpg`). |
| Secondary Text | `#57534E` (Warm Stone Dark) | **7.15:1** on Ivory, **6.79:1** on Cream | Readable supporting copy well above WCAG AA 4.5:1. |
| Interactive Border | `#8C827A` (Warm Taupe) | **3.76:1** on White, **3.35:1** on Cream | Meets WCAG 1.4.11 non-text 3:1 contrast on inputs, selects, and secondary buttons. |
| Brand Crimson (Accent) | `#9E1B20` / `#7A1216` / `#6E0F13` | `#FFFFFF` text = **7.98:1** to **12.06:1** | Telkom University crimson anchor used on brand mark, S-wave auth/form headers, and primary actions. |
| Soft Blush Surface | `#FBE9E9` with `#7A1216` text | **9.31:1** | Secondary highlight surface taken directly from top-left swatch of `referensi warna.jpg`. |
| Obsidian Contrast CTA | `#1C1917` with `#FFFFFF` text | **17.49:1** | High-contrast CTA button inside crimson auth sheets (matching dark button on colored sheet in `referensi web ui.jpg`). |

## Identity Motifs

1. **Layered Crimson Arcs (`referensi warna.jpg`)**: Overlapping smooth circular arcs in deep-to-warm crimson (`#6E0F13` → `#9E1B20` → `#BA292E`) used strictly inside hero/header banners to establish visual depth and separate header hierarchy from form/list content (R-01).
2. **S-Wave Sheet Transition (`referensi web ui.jpg`)**: Smooth organic wave dividing the light brand header from the crimson form sheet on `/login` and `/register`, and framing the campus silhouette header on the Reporter form.

## One-Line Decision Log (R-31 & Purpose-Gate Reasons)

- **Color & Layered Crimson Arcs (R-01):** Layered crimson arcs from `referensi warna.jpg` are confined to hero/auth header surfaces to anchor Tel-U identity and separate page headers from white workspaces, while keeping text over solid `#6E0F13`/`#9E1B20` zones at ≥ 7.98:1 contrast.
- **Typography (R-06):** Clean geometric-humanist sans (`Plus Jakarta Sans` / system UI sans stack with zero render-blocking third-party stylesheet requests) with fluid `clamp()` headings for fast scanning on phones in corridors or classrooms.
- **Layout & Rhythm (R-05, R-14):** Landing page keeps focus on two clean, contrasting blocks (asymmetric curved crimson hero banner with a single prominent `Buat Laporan` CTA + soft-blush `Bagaimana Cara Membuat Laporan?` workflow card), while visual category image cards (`Ruang Kelas` & `Infrastruktur Umum`) live directly inside the Reporter form where the selection happens.
- **Border Radius Hierarchy (R-11):** Cards use `20px–24px` (`rounded-2xl`/`rounded-3xl`), inputs and buttons use `12px` (`rounded-xl`), and status chips use `8px` (`rounded-lg`), avoiding uniform pill shapes.
- **Elevation / Shadow (R-12):** Soft warm elevation (`shadow-sm`) appears only on primary interactive cards to lift them from `#FAF7F4` ivory; inner groups and badges sit flat with crisp borders.
- **Icons & Supporting Illustrations (R-04, R-22):** Custom campus facility illustrations (`campus-hero.png`, `category-classroom.png`, `category-infrastructure.png`) and inline SVG silhouettes depict actual lecture projectors, AC units, campus corridors, and location pins rather than generic AI sparkles or stock stick figures.
- **Button Arrows & Badges (R-08, R-09):** No decorative arrows on buttons (only external Google Maps link carries an external-tab icon with text), no eyebrow badge above H1, and badges strictly communicate real report/classification states.
- **Motion (R-19):** Dial MOTION 1 uses only fast hover/active/focus color transitions for tactile feedback and disables transitions when `prefers-reduced-motion: reduce` is active.
