import type {
  AttachmentItem,
  AuthUser,
  ClassificationChangeEntry,
  InAppNotificationItem,
  InAppNotificationMeta,
  LocationCategory,
  PaginationMeta,
  ReportItem,
  SLAPrioritySummary,
  SLASummary,
  StatusHistoryEntry,
  TechnicianLinkCodeIssue,
  TechnicianProfile,
  TelegramGroupItem,
  TelegramGroupPurpose,
} from "./api";

export type DemoRole = "REPORTER" | "ADMIN";

const DEMO_REPORTER_USER: AuthUser = {
  id: "demo-user-reporter",
  email: "pelapor.contoh@demo.ilapor.local",
  full_name: "Pelapor Contoh (Mode Pratinjau)",
  role: "REPORTER",
  is_active: true,
  created_at: "2026-12-10T02:00:00Z",
  updated_at: "2026-12-10T02:00:00Z",
};

const DEMO_ADMIN_USER: AuthUser = {
  id: "demo-user-admin",
  email: "admin.contoh@demo.ilapor.local",
  full_name: "Admin Sarpras Contoh (Mode Pratinjau)",
  role: "ADMIN",
  is_active: true,
  created_at: "2026-12-01T01:00:00Z",
  updated_at: "2026-12-01T01:00:00Z",
};

function makeInitialReports(): ReportItem[] {
  return [
    {
      id: "demo-rep-001",
      ticket_number: 101,
      ticket_code: "CONTOH-001",
      reporter_id: DEMO_REPORTER_USER.id,
      description:
        "[Data Contoh] Proyektor utama di ruang kelas TULT 0304 mati total saat perkuliahan berlangsung.",
      location_note: "Gedung TULT Lantai 3 Ruang 0304",
      latitude: -6.973007,
      longitude: 107.63031,
      gps_accuracy_m: 14,
      status: "DISPATCHED",
      ai_status: "COMPLETED",
      location_category: "CLASSROOM",
      category_source: "AI",
      priority_score: 4,
      priority_source: "AI",
      damage_summary: "Simulasi AI: Proyektor ruang kelas tidak menyala dan menghambat kuliah.",
      priority_reason:
        "Contoh alasan prioritas: Perangkat utama ruang kuliah terganggu tanpa bahaya keselamatan langsung.",
      created_at: "2026-12-18T02:00:00Z",
      updated_at: "2026-12-18T02:01:00Z",
      location: {
        latitude: -6.973007,
        longitude: 107.63031,
        accuracy_m: 14,
        note: "Gedung TULT Lantai 3 Ruang 0304",
        maps_url: "https://www.google.com/maps?q=-6.973007,107.630310",
      },
      classification: {
        location_category: "CLASSROOM",
        category_source: "AI",
        priority_score: 4,
        priority_source: "AI",
        damage_summary: "Simulasi AI: Proyektor ruang kelas tidak menyala dan menghambat kuliah.",
        priority_reason:
          "Contoh alasan prioritas: Perangkat utama ruang kuliah terganggu tanpa bahaya keselamatan langsung.",
      },
      sla: {
        response_due_at: "2026-12-18T03:00:00Z",
        response_breached: true,
        resolution_due_at: "2026-12-20T02:00:00Z",
        resolution_breached: false,
        review_breached: false,
      },
      assignee: null,
      timestamps: {
        created_at: "2026-12-18T02:00:00Z",
        dispatched_at: "2026-12-18T02:01:00Z",
        updated_at: "2026-12-18T02:01:00Z",
      },
      attachments: [
        {
          id: "demo-att-001",
          report_id: "demo-rep-001",
          kind: "BEFORE",
          original_filename: "contoh-proyektor-kelas.webp",
          mime_type: "image/webp",
          size_bytes: 36864,
          source: "WEB",
          url: "/images/category-classroom.webp",
          created_at: "2026-12-18T02:00:00Z",
        },
      ],
      review_breached: false,
      response_breached: true,
      resolution_breached: false,
    },
    {
      id: "demo-rep-002",
      ticket_number: 102,
      ticket_code: "CONTOH-002",
      reporter_id: DEMO_REPORTER_USER.id,
      description:
        "[Data Contoh] Lampu koridor lantai 2 dekat tangga utama padam dan area menjadi gelap saat malam.",
      location_note: "Koridor Gedung Bangkit Lantai 2",
      latitude: -6.9738,
      longitude: 107.6311,
      status: "IN_PROGRESS",
      ai_status: "COMPLETED",
      location_category: "PUBLIC_INFRASTRUCTURE",
      category_source: "AI",
      priority_score: 3,
      priority_source: "AI",
      damage_summary: "Simulasi AI: Penerangan koridor padam sebagian di jalur pejalan kaki.",
      priority_reason:
        "Contoh alasan prioritas: Mengganggu kenyamanan akses umum namun masih ada pencahayaan alternatif.",
      assigned_technician_id: "demo-tech-002",
      created_at: "2026-12-17T10:00:00Z",
      updated_at: "2026-12-17T11:30:00Z",
      location: {
        latitude: -6.9738,
        longitude: 107.6311,
        note: "Koridor Gedung Bangkit Lantai 2",
        maps_url: "https://www.google.com/maps?q=-6.973800,107.631100",
      },
      classification: {
        location_category: "PUBLIC_INFRASTRUCTURE",
        category_source: "AI",
        priority_score: 3,
        priority_source: "AI",
        damage_summary: "Simulasi AI: Penerangan koridor padam sebagian di jalur pejalan kaki.",
        priority_reason:
          "Contoh alasan prioritas: Mengganggu kenyamanan akses umum namun masih ada pencahayaan alternatif.",
      },
      sla: {
        response_due_at: "2026-12-17T14:00:00Z",
        response_breached: false,
        resolution_due_at: "2026-12-20T10:00:00Z",
        resolution_breached: false,
        review_breached: false,
      },
      assignee: {
        id: "demo-tech-002",
        full_name: "Teknisi Infrastruktur (Contoh)",
        specialization: "PUBLIC_INFRASTRUCTURE",
      },
      timestamps: {
        created_at: "2026-12-17T10:00:00Z",
        dispatched_at: "2026-12-17T10:02:00Z",
        assigned_at: "2026-12-17T10:35:00Z",
        started_at: "2026-12-17T11:30:00Z",
        updated_at: "2026-12-17T11:30:00Z",
      },
      attachments: [
        {
          id: "demo-att-002",
          report_id: "demo-rep-002",
          kind: "BEFORE",
          original_filename: "contoh-koridor-infrastruktur.webp",
          mime_type: "image/webp",
          size_bytes: 23552,
          source: "WEB",
          url: "/images/category-infrastructure.webp",
          created_at: "2026-12-17T10:00:00Z",
        },
      ],
      review_breached: false,
      response_breached: false,
      resolution_breached: false,
    },
    {
      id: "demo-rep-003",
      ticket_number: 103,
      ticket_code: "CONTOH-003",
      reporter_id: DEMO_REPORTER_USER.id,
      description:
        "[Data Contoh] AC ruang kelas GKU 0205 bocor dan menetes ke lantai dekat meja mahasiswa.",
      location_note: "Gedung Kuliah Umum (GKU) Ruang 0205",
      status: "COMPLETED",
      ai_status: "COMPLETED",
      location_category: "CLASSROOM",
      category_source: "ADMIN",
      priority_score: 4,
      priority_source: "ADMIN",
      damage_summary: "Simulasi AI: Kebocoran air pada unit AC ruang kelas GKU 0205.",
      priority_reason: "Contoh koreksi Admin: Ditetapkan prioritas Tinggi agar kelas segera nyaman dipakai.",
      assigned_technician_id: "demo-tech-001",
      created_at: "2026-12-16T01:30:00Z",
      updated_at: "2026-12-16T05:15:00Z",
      location: {
        note: "Gedung Kuliah Umum (GKU) Ruang 0205",
      },
      classification: {
        location_category: "CLASSROOM",
        category_source: "ADMIN",
        priority_score: 4,
        priority_source: "ADMIN",
        damage_summary: "Simulasi AI: Kebocoran air pada unit AC ruang kelas GKU 0205.",
        priority_reason:
          "Contoh koreksi Admin: Ditetapkan prioritas Tinggi agar kelas segera nyaman dipakai.",
      },
      sla: {
        response_due_at: "2026-12-16T02:30:00Z",
        response_breached: false,
        resolution_due_at: "2026-12-18T01:30:00Z",
        resolution_breached: false,
        review_breached: false,
      },
      assignee: {
        id: "demo-tech-001",
        full_name: "Teknisi Ruang Kelas (Contoh)",
        specialization: "CLASSROOM",
      },
      timestamps: {
        created_at: "2026-12-16T01:30:00Z",
        dispatched_at: "2026-12-16T01:32:00Z",
        assigned_at: "2026-12-16T01:55:00Z",
        started_at: "2026-12-16T02:20:00Z",
        completed_at: "2026-12-16T05:15:00Z",
        updated_at: "2026-12-16T05:15:00Z",
      },
      attachments: [
        {
          id: "demo-att-003a",
          report_id: "demo-rep-003",
          kind: "BEFORE",
          original_filename: "contoh-before-ac.webp",
          mime_type: "image/webp",
          size_bytes: 36864,
          source: "WEB",
          url: "/images/category-classroom.webp",
          created_at: "2026-12-16T01:30:00Z",
        },
        {
          id: "demo-att-003b",
          report_id: "demo-rep-003",
          kind: "AFTER",
          original_filename: "contoh-after-ac.webp",
          mime_type: "image/webp",
          size_bytes: 36864,
          source: "TELEGRAM",
          url: "/images/category-classroom.webp",
          created_at: "2026-12-16T05:10:00Z",
        },
      ],
      review_breached: false,
      response_breached: false,
      resolution_breached: false,
    },
    {
      id: "demo-rep-004",
      ticket_number: 104,
      ticket_code: "CONTOH-004",
      reporter_id: DEMO_REPORTER_USER.id,
      description:
        "[Data Contoh] Foto buram dan lokasi belum spesifik sehingga ditandai needs_review untuk pemeriksaan manual Admin.",
      location_note: "Area Gedung Perkuliahan",
      status: "NEEDS_REVIEW",
      ai_status: "COMPLETED",
      location_category: null,
      priority_score: null,
      damage_summary: "Simulasi AI: Informasi visual terbatas; membutuhkan penetapan manual Admin.",
      created_at: "2026-12-18T03:00:00Z",
      updated_at: "2026-12-18T03:01:00Z",
      location: {
        note: "Area Gedung Perkuliahan",
      },
      classification: {
        location_category: null,
        priority_score: null,
        damage_summary: "Simulasi AI: Informasi visual terbatas; membutuhkan penetapan manual Admin.",
      },
      sla: {
        review_due_at: "2026-12-18T03:15:00Z",
        review_breached: true,
        response_breached: false,
        resolution_breached: false,
      },
      assignee: null,
      timestamps: {
        created_at: "2026-12-18T03:00:00Z",
        needs_review_at: "2026-12-18T03:01:00Z",
        updated_at: "2026-12-18T03:01:00Z",
      },
      attachments: [
        {
          id: "demo-att-004",
          report_id: "demo-rep-004",
          kind: "BEFORE",
          original_filename: "contoh-tinjauan-manual.webp",
          mime_type: "image/webp",
          size_bytes: 23552,
          source: "WEB",
          url: "/images/category-infrastructure.webp",
          created_at: "2026-12-18T03:00:00Z",
        },
      ],
      review_breached: true,
      response_breached: false,
      resolution_breached: false,
    },
  ];
}

function makeInitialHistory(): Record<string, StatusHistoryEntry[]> {
  return {
    "demo-rep-001": [
      {
        id: 1,
        report_id: "demo-rep-001",
        from_status: null,
        to_status: "SUBMITTED",
        actor_type: "REPORTER",
        note: "Contoh laporan diterima (data simulasi pratinjau).",
        created_at: "2026-12-18T02:00:00Z",
      },
      {
        id: 2,
        report_id: "demo-rep-001",
        from_status: "SUBMITTED",
        to_status: "DISPATCHED",
        actor_type: "SYSTEM",
        note: "Simulasi klasifikasi Gemini Vision (Ruang Kelas, Prioritas 4).",
        created_at: "2026-12-18T02:01:00Z",
      },
      {
        id: 3,
        report_id: "demo-rep-001",
        from_status: "DISPATCHED",
        to_status: "DISPATCHED",
        actor_type: "SYSTEM",
        note: "Contoh catatan eskalasi SLA respons dimasukkan ke antrean notifikasi.",
        created_at: "2026-12-18T03:01:00Z",
      },
    ],
    "demo-rep-002": [
      {
        id: 4,
        report_id: "demo-rep-002",
        from_status: null,
        to_status: "SUBMITTED",
        actor_type: "REPORTER",
        note: "Contoh laporan diterima.",
        created_at: "2026-12-17T10:00:00Z",
      },
      {
        id: 5,
        report_id: "demo-rep-002",
        from_status: "SUBMITTED",
        to_status: "DISPATCHED",
        actor_type: "SYSTEM",
        note: "Simulasi klasifikasi AI (Infrastruktur Umum, Prioritas 3).",
        created_at: "2026-12-17T10:02:00Z",
      },
      {
        id: 6,
        report_id: "demo-rep-002",
        from_status: "DISPATCHED",
        to_status: "ASSIGNED",
        actor_type: "TECHNICIAN",
        note: "Simulasi klaim tugas oleh Teknisi Infrastruktur via Bot Telegram.",
        created_at: "2026-12-17T10:35:00Z",
      },
      {
        id: 7,
        report_id: "demo-rep-002",
        from_status: "ASSIGNED",
        to_status: "IN_PROGRESS",
        actor_type: "TECHNICIAN",
        note: "Simulasi teknisi mulai melakukan perbaikan.",
        created_at: "2026-12-17T11:30:00Z",
      },
    ],
    "demo-rep-003": [
      {
        id: 8,
        report_id: "demo-rep-003",
        from_status: null,
        to_status: "SUBMITTED",
        actor_type: "REPORTER",
        note: "Contoh laporan diterima.",
        created_at: "2026-12-16T01:30:00Z",
      },
      {
        id: 9,
        report_id: "demo-rep-003",
        from_status: "IN_PROGRESS",
        to_status: "COMPLETED",
        actor_type: "TECHNICIAN",
        note: "Simulasi perbaikan selesai dengan foto After.",
        created_at: "2026-12-16T05:15:00Z",
      },
    ],
    "demo-rep-004": [
      {
        id: 10,
        report_id: "demo-rep-004",
        from_status: null,
        to_status: "SUBMITTED",
        actor_type: "REPORTER",
        note: "Contoh laporan diterima.",
        created_at: "2026-12-18T03:00:00Z",
      },
      {
        id: 11,
        report_id: "demo-rep-004",
        from_status: "SUBMITTED",
        to_status: "NEEDS_REVIEW",
        actor_type: "SYSTEM",
        note: "Simulasi AI menandai needs_review=true karena foto kurang jelas.",
        created_at: "2026-12-18T03:01:00Z",
      },
    ],
  };
}

function makeInitialClassChanges(): Record<string, ClassificationChangeEntry[]> {
  return {
    "demo-rep-003": [
      {
        id: 1,
        report_id: "demo-rep-003",
        old_location_category: "CLASSROOM",
        new_location_category: "CLASSROOM",
        old_priority_score: 3,
        new_priority_score: 4,
        old_category_source: "AI",
        old_priority_source: "AI",
        new_source: "ADMIN",
        changed_by_user_id: DEMO_ADMIN_USER.id,
        reason: "Contoh audit koreksi Admin: Ruang kuliah dipakai ujian siang ini.",
        created_at: "2026-12-16T01:40:00Z",
      },
    ],
  };
}

function makeInitialTechnicians(): TechnicianProfile[] {
  return [
    {
      id: "demo-tech-001",
      full_name: "Teknisi Ruang Kelas (Contoh)",
      specialization: "CLASSROOM",
      telegram_user_id: 1000001,
      telegram_username: "contoh_teknisi_kelas",
      is_active: true,
      onboarding_status: "ACTIVE",
      created_at: "2026-12-05T08:00:00Z",
      updated_at: "2026-12-05T08:15:00Z",
    },
    {
      id: "demo-tech-002",
      full_name: "Teknisi Infrastruktur (Contoh)",
      specialization: "PUBLIC_INFRASTRUCTURE",
      telegram_user_id: 1000002,
      telegram_username: "contoh_teknisi_infra",
      is_active: true,
      onboarding_status: "ACTIVE",
      created_at: "2026-12-05T08:05:00Z",
      updated_at: "2026-12-05T08:20:00Z",
    },
  ];
}

function makeInitialTelegramGroups(): TelegramGroupItem[] {
  return [
    {
      id: "demo-tg-001",
      chat_id: -1000000000001,
      title: "[Contoh] Grup Teknisi Ruang Kelas",
      purpose: "TECHNICIAN_GROUP",
      specialization: "CLASSROOM",
      is_active: true,
      created_at: "2026-12-05T08:00:00Z",
    },
    {
      id: "demo-tg-002",
      chat_id: -1000000000002,
      title: "[Contoh] Grup Teknisi Infrastruktur Umum",
      purpose: "TECHNICIAN_GROUP",
      specialization: "PUBLIC_INFRASTRUCTURE",
      is_active: true,
      created_at: "2026-12-05T08:00:00Z",
    },
    {
      id: "demo-tg-003",
      chat_id: -1000000000003,
      title: "[Contoh] Grup Alert Admin & SLA",
      purpose: "ADMIN_ALERT",
      is_active: true,
      created_at: "2026-12-05T08:00:00Z",
    },
  ];
}

function makeInitialNotifications(): InAppNotificationItem[] {
  return [
    {
      id: "demo-notif-001",
      report_id: "demo-rep-001",
      event_type: "REPORT_DISPATCHED",
      ticket_code: "CONTOH-001",
      title: "Laporan diteruskan ke teknisi (Simulasi)",
      message: "CONTOH-001 telah diklasifikasikan sebagai Ruang Kelas (Prioritas 4).",
      report_status: "DISPATCHED",
      created_at: "2026-12-18T02:01:00Z",
    },
    {
      id: "demo-notif-002",
      report_id: "demo-rep-002",
      event_type: "STATUS_CHANGED",
      ticket_code: "CONTOH-002",
      title: "Perbaikan sedang dikerjakan (Simulasi)",
      message: "Teknisi Infrastruktur (Contoh) mulai memperbaiki lampu koridor.",
      report_status: "IN_PROGRESS",
      created_at: "2026-12-17T11:30:00Z",
    },
    {
      id: "demo-notif-003",
      report_id: "demo-rep-003",
      event_type: "REPORT_COMPLETED",
      ticket_code: "CONTOH-003",
      title: "Perbaikan selesai (Simulasi)",
      message: "CONTOH-003 telah selesai diperbaiki beserta contoh foto After.",
      report_status: "COMPLETED",
      read_at: "2026-12-16T06:00:00Z",
      created_at: "2026-12-16T05:15:00Z",
    },
  ];
}

// Pure in-memory demo store. Never calls fetch() and never persists to PostgreSQL or any server.
let activeDemoRole: DemoRole = "REPORTER";
let demoReports: ReportItem[] = makeInitialReports();
let demoHistory: Record<string, StatusHistoryEntry[]> = makeInitialHistory();
let demoClassChanges: Record<string, ClassificationChangeEntry[]> = makeInitialClassChanges();
let demoTechnicians: TechnicianProfile[] = makeInitialTechnicians();
let demoTelegramGroups: TelegramGroupItem[] = makeInitialTelegramGroups();
let demoNotifications: InAppNotificationItem[] = makeInitialNotifications();
let nextDemoSeq = 105;

export function resetDemoStore(): void {
  activeDemoRole = "REPORTER";
  demoReports = makeInitialReports();
  demoHistory = makeInitialHistory();
  demoClassChanges = makeInitialClassChanges();
  demoTechnicians = makeInitialTechnicians();
  demoTelegramGroups = makeInitialTelegramGroups();
  demoNotifications = makeInitialNotifications();
  nextDemoSeq = 105;
}

export function setDemoRole(role: DemoRole): void {
  activeDemoRole = role;
}

export function getDemoUserForRole(role: DemoRole): AuthUser {
  return role === "ADMIN" ? { ...DEMO_ADMIN_USER } : { ...DEMO_REPORTER_USER };
}

function getActiveDemoUser(): AuthUser {
  if (typeof window !== "undefined") {
    const p = window.location.pathname;
    if (p.startsWith("/admin")) {
      activeDemoRole = "ADMIN";
    } else if (p.startsWith("/reporter")) {
      activeDemoRole = "REPORTER";
    }
  }
  return getDemoUserForRole(activeDemoRole);
}

function filterDemoReports(params: Record<string, string | number | boolean | undefined>): {
  data: ReportItem[];
  meta: PaginationMeta;
} {
  let list = [...demoReports];
  const status = typeof params.status === "string" ? params.status : "";
  const category = typeof params.category === "string" ? params.category : "";
  const priority = params.priority !== undefined && params.priority !== "" ? Number(params.priority) : null;
  const query = typeof params.q === "string" ? params.q.trim().toLowerCase() : "";
  const slaBreached = params.sla_breached === true || params.sla_breached === "true";

  if (status) {
    list = list.filter((r) => r.status === status);
  }
  if (category) {
    list = list.filter((r) => r.location_category === category);
  }
  if (priority && Number.isFinite(priority)) {
    list = list.filter((r) => r.priority_score === priority);
  }
  if (slaBreached) {
    list = list.filter((r) => r.review_breached || r.response_breached || r.resolution_breached);
  }
  if (query) {
    list = list.filter(
      (r) =>
        r.ticket_code.toLowerCase().includes(query) ||
        r.description.toLowerCase().includes(query) ||
        (r.location_note || "").toLowerCase().includes(query)
    );
  }

  const page = Number(params.page) > 0 ? Number(params.page) : 1;
  const pageSize = Number(params.page_size) > 0 ? Number(params.page_size) : 20;
  const start = (page - 1) * pageSize;
  return {
    data: list.slice(start, start + pageSize),
    meta: { page, page_size: pageSize, total: list.length },
  };
}

function computeDemoSLASummary(): SLASummary {
  const total = demoReports.length;
  const open = demoReports.filter((r) =>
    ["SUBMITTED", "NEEDS_REVIEW", "DISPATCHED", "ASSIGNED", "IN_PROGRESS"].includes(r.status)
  ).length;
  const completed = demoReports.filter((r) => r.status === "COMPLETED").length;
  const needsReview = demoReports.filter((r) => r.status === "NEEDS_REVIEW").length;
  const rejected = demoReports.filter((r) => r.status === "REJECTED").length;
  const reviewBreached = demoReports.filter((r) => r.review_breached).length;
  const activeBreached = demoReports.filter(
    (r) => r.review_breached || r.response_breached || r.resolution_breached
  ).length;

  let responseMet = 0;
  let responseBreached = 0;
  let resolutionMet = 0;
  let resolutionBreached = 0;

  for (const r of demoReports) {
    if (r.sla.response_due_at) {
      if (r.response_breached) responseBreached++;
      else if (r.timestamps.assigned_at) responseMet++;
    }
    if (r.sla.resolution_due_at) {
      if (r.resolution_breached) resolutionBreached++;
      else if (r.timestamps.completed_at) resolutionMet++;
    }
  }

  const pct = (met: number, breached: number): number | null => {
    const denom = met + breached;
    return denom > 0 ? Math.round((met * 1000) / denom) / 10 : null;
  };

  const byPriority: SLAPrioritySummary[] = [5, 4, 3, 2, 1].map((score) => {
    const subset = demoReports.filter((r) => r.priority_score === score);
    const rMet = subset.filter((r) => r.sla.response_due_at && !r.response_breached && r.timestamps.assigned_at).length;
    const rBreach = subset.filter((r) => r.response_breached).length;
    const resMet = subset.filter((r) => r.sla.resolution_due_at && !r.resolution_breached && r.timestamps.completed_at).length;
    const resBreach = subset.filter((r) => r.resolution_breached).length;
    return {
      priority_score: score,
      total_reports: subset.length,
      open_reports: subset.filter((r) => ["DISPATCHED", "ASSIGNED", "IN_PROGRESS"].includes(r.status)).length,
      completed_reports: subset.filter((r) => r.status === "COMPLETED").length,
      response_met: rMet,
      response_breached: rBreach,
      resolution_met: resMet,
      resolution_breached: resBreach,
      response_compliance_pct: pct(rMet, rBreach),
      resolution_compliance_pct: pct(resMet, resBreach),
    };
  });

  return {
    evaluated_at: new Date().toISOString(),
    total_reports: total,
    open_reports: open,
    completed_reports: completed,
    needs_review_reports: needsReview,
    rejected_reports: rejected,
    review_breached: reviewBreached,
    active_breached_reports: activeBreached,
    response_met: responseMet,
    response_breached: responseBreached,
    resolution_met: resolutionMet,
    resolution_breached: resolutionBreached,
    response_compliance_pct: pct(responseMet, responseBreached),
    resolution_compliance_pct: pct(resolutionMet, resolutionBreached),
    by_priority: byPriority,
  };
}

export const demoApi = {
  async getMe(): Promise<AuthUser> {
    return getActiveDemoUser();
  },
  async login(email: string): Promise<AuthUser> {
    const role: DemoRole = email.toLowerCase().includes("admin") ? "ADMIN" : "REPORTER";
    activeDemoRole = role;
    return getDemoUserForRole(role);
  },
  async register(fullName: string, email: string): Promise<AuthUser> {
    activeDemoRole = "REPORTER";
    return {
      ...DEMO_REPORTER_USER,
      full_name: `${fullName || "Pelapor"} (Simulasi)`,
      email: email || DEMO_REPORTER_USER.email,
    };
  },
  async logout(): Promise<void> {
    activeDemoRole = "REPORTER";
  },

  async createReport(formData: FormData): Promise<ReportItem> {
    const now = new Date().toISOString();
    const num = nextDemoSeq++;
    const id = `demo-rep-${num}`;
    const ticketCode = `CONTOH-${String(num).padStart(3, "0")}`;
    const description = String(formData.get("description") || "Laporan simulasi pratinjau UI").trim();
    const locationNote = String(formData.get("location_note") || "").trim() || null;
    const rawCat = String(formData.get("location_category") || "CLASSROOM").trim();
    const cat: LocationCategory =
      rawCat === "PUBLIC_INFRASTRUCTURE" ? "PUBLIC_INFRASTRUCTURE" : "CLASSROOM";
    const latRaw = formData.get("latitude");
    const lngRaw = formData.get("longitude");
    const lat = latRaw !== null && latRaw !== "" ? Number(latRaw) : undefined;
    const lng = lngRaw !== null && lngRaw !== "" ? Number(lngRaw) : undefined;

    const previewImg =
      cat === "PUBLIC_INFRASTRUCTURE"
        ? "/images/category-infrastructure.webp"
        : "/images/category-classroom.webp";

    const created: ReportItem = {
      id,
      ticket_number: num,
      ticket_code: ticketCode,
      reporter_id: DEMO_REPORTER_USER.id,
      description: `[Simulasi Lokal] ${description}`,
      location_note: locationNote,
      latitude: lat,
      longitude: lng,
      status: "SUBMITTED",
      ai_status: "PENDING",
      location_category: cat,
      category_source: "AI",
      priority_score: null,
      damage_summary: "Simulasi UI saja (tidak dikirim ke server maupun Gemini AI).",
      created_at: now,
      updated_at: now,
      location: {
        latitude: lat,
        longitude: lng,
        note: locationNote || undefined,
        maps_url:
          lat !== undefined && lng !== undefined
            ? `https://www.google.com/maps?q=${lat.toFixed(6)},${lng.toFixed(6)}`
            : undefined,
      },
      classification: {
        location_category: cat,
        category_source: "AI",
        priority_score: null,
        damage_summary: "Simulasi UI saja (tidak dikirim ke server maupun Gemini AI).",
      },
      sla: {
        review_breached: false,
        response_breached: false,
        resolution_breached: false,
      },
      assignee: null,
      timestamps: {
        created_at: now,
        updated_at: now,
      },
      attachments: [
        {
          id: `demo-att-${num}`,
          report_id: id,
          kind: "BEFORE",
          original_filename: "simulasi-pratinjau.webp",
          mime_type: "image/webp",
          size_bytes: 32768,
          source: "WEB",
          url: previewImg,
          created_at: now,
        },
      ],
      review_breached: false,
      response_breached: false,
      resolution_breached: false,
    };

    demoReports = [created, ...demoReports];
    demoHistory[id] = [
      {
        id: Date.now(),
        report_id: id,
        from_status: null,
        to_status: "SUBMITTED",
        actor_type: "REPORTER",
        note: "Simulasi pengiriman di memori browser (tidak tersimpan ke server).",
        created_at: now,
      },
    ];
    demoNotifications = [
      {
        id: `demo-notif-${num}`,
        report_id: id,
        event_type: "REPORT_CREATED",
        ticket_code: ticketCode,
        title: "Laporan simulasi dibuat (lokal)",
        message: `${ticketCode} hanya disimpan sementara di browser Anda (Mode Pratinjau).`,
        report_status: "SUBMITTED",
        created_at: now,
      },
      ...demoNotifications,
    ];
    return created;
  },

  async listReports(params: Record<string, string | number | boolean | undefined> = {}) {
    return filterDemoReports(params);
  },

  async getReport(id: string): Promise<ReportItem> {
    const found = demoReports.find((r) => r.id === id);
    if (!found) {
      throw new Error("Laporan contoh tidak ditemukan.");
    }
    return { ...found };
  },

  async getReportHistory(id: string): Promise<StatusHistoryEntry[]> {
    return [...(demoHistory[id] || [])];
  },

  async updateReportLocation(
    id: string,
    payload: { location_note?: string; latitude?: number; longitude?: number; gps_accuracy_m?: number }
  ): Promise<ReportItem> {
    const idx = demoReports.findIndex((r) => r.id === id);
    if (idx < 0) throw new Error("Laporan contoh tidak ditemukan.");
    const next = {
      ...demoReports[idx],
      location_note: payload.location_note ?? demoReports[idx].location_note,
      latitude: payload.latitude ?? demoReports[idx].latitude,
      longitude: payload.longitude ?? demoReports[idx].longitude,
      updated_at: new Date().toISOString(),
    };
    demoReports[idx] = next;
    return next;
  },

  async uploadBeforePhoto(reportId: string): Promise<AttachmentItem> {
    const now = new Date().toISOString();
    return {
      id: `demo-att-up-${Date.now()}`,
      report_id: reportId,
      kind: "BEFORE",
      original_filename: "simulasi-upload.webp",
      mime_type: "image/webp",
      size_bytes: 24576,
      source: "WEB",
      url: "/images/category-classroom.webp",
      created_at: now,
    };
  },

  async listAdminReports(params: Record<string, string | number | boolean | undefined> = {}) {
    return filterDemoReports(params);
  },

  async adminSetClassification(
    reportId: string,
    payload: { location_category: LocationCategory; priority_score: number; reason: string }
  ): Promise<ReportItem> {
    const idx = demoReports.findIndex((r) => r.id === reportId);
    if (idx < 0) throw new Error("Laporan contoh tidak ditemukan.");
    const prev = demoReports[idx];
    const now = new Date().toISOString();
    const nextStatus = prev.status === "NEEDS_REVIEW" || prev.status === "SUBMITTED" ? "DISPATCHED" : prev.status;
    const updated: ReportItem = {
      ...prev,
      status: nextStatus,
      location_category: payload.location_category,
      category_source: "ADMIN",
      priority_score: payload.priority_score,
      priority_source: "ADMIN",
      priority_reason: `[Simulasi Admin - tidak tersimpan ke server] ${payload.reason}`,
      review_breached: false,
      updated_at: now,
      classification: {
        ...prev.classification,
        location_category: payload.location_category,
        category_source: "ADMIN",
        priority_score: payload.priority_score,
        priority_source: "ADMIN",
        priority_reason: `[Simulasi Admin - tidak tersimpan ke server] ${payload.reason}`,
      },
      sla: {
        ...prev.sla,
        review_breached: false,
      },
    };
    demoReports[idx] = updated;
    demoClassChanges[reportId] = [
      {
        id: Date.now(),
        report_id: reportId,
        old_location_category: prev.location_category,
        new_location_category: payload.location_category,
        old_priority_score: prev.priority_score,
        new_priority_score: payload.priority_score,
        old_category_source: prev.category_source || null,
        old_priority_source: prev.priority_source || null,
        new_source: "ADMIN",
        changed_by_user_id: DEMO_ADMIN_USER.id,
        reason: `[Simulasi Lokal] ${payload.reason}`,
        created_at: now,
      },
      ...(demoClassChanges[reportId] || []),
    ];
    demoHistory[reportId] = [
      ...(demoHistory[reportId] || []),
      {
        id: Date.now(),
        report_id: reportId,
        from_status: prev.status,
        to_status: nextStatus,
        actor_type: "ADMIN",
        note: `Simulasi perubahan klasifikasi di memori browser (tidak tersimpan ke server): ${payload.reason}`,
        created_at: now,
      },
    ];
    return updated;
  },

  async getClassificationChanges(reportId: string): Promise<ClassificationChangeEntry[]> {
    return [...(demoClassChanges[reportId] || [])];
  },

  async adminRejectReport(reportId: string, reason: string): Promise<ReportItem> {
    return mutateDemoStatus(reportId, "REJECTED", `Simulasi penolakan (tidak tersimpan ke server): ${reason}`);
  },

  async adminReassignReport(reportId: string, reason: string): Promise<ReportItem> {
    return mutateDemoStatus(reportId, "DISPATCHED", `Simulasi lepas penugasan (tidak tersimpan ke server): ${reason}`, true);
  },

  async adminReopenReport(reportId: string, reason: string): Promise<ReportItem> {
    return mutateDemoStatus(reportId, "DISPATCHED", `Simulasi buka kembali (tidak tersimpan ke server): ${reason}`, true);
  },

  async listTechnicians(): Promise<{ data: TechnicianProfile[]; meta: PaginationMeta }> {
    return {
      data: [...demoTechnicians],
      meta: { page: 1, page_size: 50, total: demoTechnicians.length },
    };
  },

  async createTechnician(payload: {
    full_name: string;
    specialization: LocationCategory;
    is_active?: boolean;
  }): Promise<TechnicianProfile> {
    const now = new Date().toISOString();
    const created: TechnicianProfile = {
      id: `demo-tech-${Date.now()}`,
      full_name: `${payload.full_name} (Simulasi)`,
      specialization: payload.specialization,
      is_active: payload.is_active ?? true,
      onboarding_status: "PENDING_LINK",
      created_at: now,
      updated_at: now,
    };
    demoTechnicians = [created, ...demoTechnicians];
    return created;
  },

  async updateTechnician(
    id: string,
    payload: { full_name?: string; specialization?: LocationCategory; is_active?: boolean }
  ): Promise<TechnicianProfile> {
    const idx = demoTechnicians.findIndex((t) => t.id === id);
    if (idx < 0) throw new Error("Teknisi contoh tidak ditemukan.");
    const updated: TechnicianProfile = {
      ...demoTechnicians[idx],
      full_name: payload.full_name ?? demoTechnicians[idx].full_name,
      specialization: payload.specialization ?? demoTechnicians[idx].specialization,
      is_active: payload.is_active ?? demoTechnicians[idx].is_active,
      updated_at: new Date().toISOString(),
    };
    demoTechnicians[idx] = updated;
    return updated;
  },

  async setTechnicianStatus(id: string, isActive: boolean): Promise<TechnicianProfile> {
    return demoApi.updateTechnician(id, { is_active: isActive });
  },

  async deleteTechnician(id: string): Promise<void> {
    demoTechnicians = demoTechnicians.filter((t) => t.id !== id);
  },

  async createTechnicianLinkCode(id: string): Promise<TechnicianLinkCodeIssue> {
    const expires = new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString();
    return {
      technician_id: id,
      code: "DEMO-CONTOH-01",
      expires_at: expires,
      instruction:
        "Simulasi visual saja: kode ini tidak tersimpan ke server dan tidak aktif di bot Telegram asli.",
    };
  },

  async listTelegramGroups(): Promise<TelegramGroupItem[]> {
    return [...demoTelegramGroups];
  },

  async upsertTelegramGroup(payload: {
    chat_id: number;
    title: string;
    purpose: TelegramGroupPurpose;
    specialization?: LocationCategory;
    is_active?: boolean;
  }): Promise<TelegramGroupItem> {
    const now = new Date().toISOString();
    const item: TelegramGroupItem = {
      id: `demo-tg-${Date.now()}`,
      chat_id: payload.chat_id,
      title: `[Simulasi] ${payload.title}`,
      purpose: payload.purpose,
      specialization: payload.specialization,
      is_active: payload.is_active ?? true,
      created_at: now,
    };
    demoTelegramGroups = [item, ...demoTelegramGroups.filter((g) => g.chat_id !== payload.chat_id)];
    return item;
  },

  async updateTelegramGroup(
    id: string,
    payload: { title?: string; chat_id?: number; is_active?: boolean }
  ): Promise<TelegramGroupItem> {
    const idx = demoTelegramGroups.findIndex((g) => g.id === id);
    if (idx < 0) throw new Error("Grup Telegram contoh tidak ditemukan.");
    const updated: TelegramGroupItem = {
      ...demoTelegramGroups[idx],
      title: payload.title ?? demoTelegramGroups[idx].title,
      chat_id: payload.chat_id ?? demoTelegramGroups[idx].chat_id,
      is_active: payload.is_active ?? demoTelegramGroups[idx].is_active,
    };
    demoTelegramGroups[idx] = updated;
    return updated;
  },

  async getAdminSLASummary(): Promise<SLASummary> {
    return computeDemoSLASummary();
  },

  async listNotifications(params: { unread_only?: boolean; page?: number; page_size?: number } = {}): Promise<{
    data: InAppNotificationItem[];
    meta: InAppNotificationMeta;
  }> {
    const unreadCount = demoNotifications.filter((n) => !n.read_at).length;
    const filtered = params.unread_only ? demoNotifications.filter((n) => !n.read_at) : [...demoNotifications];
    const page = params.page && params.page > 0 ? params.page : 1;
    const pageSize = params.page_size && params.page_size > 0 ? params.page_size : 30;
    const start = (page - 1) * pageSize;
    return {
      data: filtered.slice(start, start + pageSize),
      meta: { page, page_size: pageSize, total: filtered.length, unread_count: unreadCount },
    };
  },

  async markNotificationRead(id: string): Promise<InAppNotificationItem> {
    const idx = demoNotifications.findIndex((n) => n.id === id);
    if (idx < 0) throw new Error("Notifikasi contoh tidak ditemukan.");
    const updated = {
      ...demoNotifications[idx],
      read_at: demoNotifications[idx].read_at || new Date().toISOString(),
    };
    demoNotifications[idx] = updated;
    return updated;
  },
};

function mutateDemoStatus(
  reportId: string,
  nextStatus: ReportItem["status"],
  note: string,
  clearAssignee = false
): ReportItem {
  const idx = demoReports.findIndex((r) => r.id === reportId);
  if (idx < 0) throw new Error("Laporan contoh tidak ditemukan.");
  const prev = demoReports[idx];
  const now = new Date().toISOString();
  const updated: ReportItem = {
    ...prev,
    status: nextStatus,
    assignee: clearAssignee ? null : prev.assignee,
    assigned_technician_id: clearAssignee ? undefined : prev.assigned_technician_id,
    updated_at: now,
  };
  demoReports[idx] = updated;
  demoHistory[reportId] = [
    ...(demoHistory[reportId] || []),
    {
      id: Date.now(),
      report_id: reportId,
      from_status: prev.status,
      to_status: nextStatus,
      actor_type: "ADMIN",
      note,
      created_at: now,
    },
  ];
  return updated;
}
