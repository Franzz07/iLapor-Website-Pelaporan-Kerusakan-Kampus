import { demoApi } from "./demo-data";

export type UserRole = "REPORTER" | "ADMIN" | "TECHNICIAN";

export interface AuthUser {
  id: string;
  email: string;
  full_name: string;
  role: UserRole;
  is_active: boolean;
  created_at: string;
  updated_at: string;
}

export type ReportStatus =
  | "SUBMITTED"
  | "NEEDS_REVIEW"
  | "DISPATCHED"
  | "ASSIGNED"
  | "IN_PROGRESS"
  | "COMPLETED"
  | "REJECTED";

export type AIStatus =
  | "PENDING"
  | "PROCESSING"
  | "COMPLETED"
  | "FAILED"
  | "SKIPPED";

export type LocationCategory = "CLASSROOM" | "PUBLIC_INFRASTRUCTURE";

export interface AttachmentItem {
  id: string;
  report_id: string;
  kind: "BEFORE" | "AFTER";
  original_filename?: string;
  mime_type: string;
  size_bytes: number;
  source: "WEB" | "TELEGRAM";
  uploaded_by_user_id?: string;
  uploaded_by_technician_id?: string;
  url: string;
  created_at: string;
}

export interface LocationView {
  latitude?: number;
  longitude?: number;
  accuracy_m?: number;
  note?: string;
  maps_url?: string;
}

export interface ClassificationView {
  location_category: LocationCategory | null;
  category_source?: "AI" | "ADMIN";
  priority_score: number | null;
  priority_source?: "AI" | "ADMIN";
  damage_summary?: string;
  priority_reason?: string;
}

export interface SLAView {
  review_due_at?: string;
  review_breached: boolean;
  response_due_at?: string;
  response_breached: boolean;
  resolution_due_at?: string;
  resolution_breached: boolean;
}

export interface AssigneeView {
  id: string;
  full_name: string;
  specialization?: LocationCategory;
}

export interface TimestampsView {
  created_at: string;
  needs_review_at?: string;
  dispatched_at?: string;
  assigned_at?: string;
  started_at?: string;
  completed_at?: string;
  updated_at: string;
}

export interface ReportItem {
  id: string;
  ticket_number: number;
  ticket_code: string;
  reporter_id: string;
  description: string;
  location_note: string | null;
  latitude?: number;
  longitude?: number;
  gps_accuracy_m?: number;
  status: ReportStatus;
  ai_status: AIStatus;
  location_category: LocationCategory | null;
  category_source?: "AI" | "ADMIN";
  priority_score: number | null;
  priority_source?: "AI" | "ADMIN";
  damage_summary?: string;
  priority_reason?: string;
  assigned_technician_id?: string;
  created_at: string;
  updated_at: string;
  location: LocationView;
  classification: ClassificationView;
  sla: SLAView;
  assignee: AssigneeView | null;
  timestamps: TimestampsView;
  attachments?: AttachmentItem[];
  review_breached: boolean;
  response_breached: boolean;
  resolution_breached: boolean;
}

export interface StatusHistoryEntry {
  id: number;
  report_id: string;
  from_status: ReportStatus | null;
  to_status: ReportStatus;
  actor_type: "REPORTER" | "ADMIN" | "TECHNICIAN" | "SYSTEM";
  actor_user_id?: string;
  actor_technician_id?: string;
  note?: string;
  created_at: string;
}

export interface ClassificationChangeEntry {
  id: number;
  report_id: string;
  old_location_category: LocationCategory | null;
  new_location_category: LocationCategory;
  old_priority_score: number | null;
  new_priority_score: number;
  old_category_source: "AI" | "ADMIN" | null;
  old_priority_source: "AI" | "ADMIN" | null;
  new_source: "ADMIN";
  changed_by_user_id: string;
  reason: string;
  created_at: string;
}

export interface TechnicianProfile {
  id: string;
  user_id?: string;
  email?: string;
  full_name: string;
  specialization: LocationCategory;
  telegram_user_id?: number;
  telegram_username?: string;
  has_active_link_code?: boolean;
  link_code_expires_at?: string;
  is_active: boolean;
  onboarding_status: string;
  created_at: string;
  updated_at: string;
}

export interface TechnicianLinkCodeIssue {
  technician_id: string;
  code: string;
  expires_at: string;
  instruction: string;
}

export type TelegramGroupPurpose = "TECHNICIAN_GROUP" | "ADMIN_ALERT" | "ESCALATION";

export interface TelegramGroupItem {
  id: string;
  chat_id: number;
  title: string;
  purpose: TelegramGroupPurpose;
  specialization?: LocationCategory;
  is_active: boolean;
  created_at: string;
}

export interface PaginationMeta {
  page: number;
  page_size: number;
  total: number;
}

export interface SLAPrioritySummary {
  priority_score: number;
  total_reports: number;
  open_reports: number;
  completed_reports: number;
  response_met: number;
  response_breached: number;
  resolution_met: number;
  resolution_breached: number;
  response_compliance_pct: number | null;
  resolution_compliance_pct: number | null;
}

export interface SLASummary {
  evaluated_at: string;
  from?: string;
  to?: string;
  total_reports: number;
  open_reports: number;
  completed_reports: number;
  needs_review_reports: number;
  rejected_reports: number;
  review_breached: number;
  active_breached_reports: number;
  response_met: number;
  response_breached: number;
  resolution_met: number;
  resolution_breached: number;
  response_compliance_pct: number | null;
  resolution_compliance_pct: number | null;
  by_priority: SLAPrioritySummary[];
}

export interface InAppNotificationItem {
  id: string;
  report_id?: string;
  event_type: string;
  ticket_code?: string;
  title: string;
  message: string;
  report_status?: ReportStatus;
  read_at?: string;
  created_at: string;
}

export interface InAppNotificationMeta extends PaginationMeta {
  unread_count: number;
}

export interface FieldError {
  field: string;
  message: string;
}

export class ApiError extends Error {
  status: number;
  code: string;
  details: FieldError[];

  constructor(status: number, code: string, message: string, details: FieldError[] = []) {
    super(message);
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

export const IS_DEMO_MODE = process.env.NEXT_PUBLIC_DEMO_MODE === "true";

export function isBackendUnavailableError(err: unknown): boolean {
  return err instanceof ApiError && err.code === "BACKEND_UNAVAILABLE";
}

const API_BASE = (process.env.NEXT_PUBLIC_API_BASE_URL || "").replace(/\/+$/, "");

async function requestJson<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers || {});
  if (!(init.body instanceof FormData) && init.body && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }

  let res: Response;
  try {
    res = await fetch(`${API_BASE}${path}`, {
      ...init,
      headers,
      credentials: "include",
      cache: "no-store",
    });
  } catch {
    throw new ApiError(
      503,
      "BACKEND_UNAVAILABLE",
      "Server backend sedang tidak aktif atau tidak dapat dijangkau. Jalankan backend lokal untuk menggunakan fitur penuh."
    );
  }

  const contentType = res.headers.get("content-type") || "";
  const isJSON = contentType.toLowerCase().includes("application/json");
  const payload = isJSON ? await res.json().catch(() => null) : null;

  if (!res.ok) {
    if (
      res.status === 502 ||
      res.status === 503 ||
      res.status === 504 ||
      (!isJSON && res.status >= 404)
    ) {
      throw new ApiError(
        503,
        "BACKEND_UNAVAILABLE",
        "Server backend sedang tidak tersedia (offline). Jalankan backend lokal untuk mengakses data dan API sesungguhnya."
      );
    }
    const errObj = payload?.error;
    throw new ApiError(
      res.status,
      errObj?.code || "HTTP_ERROR",
      errObj?.message || `Permintaan gagal dengan status HTTP ${res.status}`,
      Array.isArray(errObj?.details) ? errObj.details : []
    );
  }

  if (payload === null) {
    throw new ApiError(
      503,
      "BACKEND_UNAVAILABLE",
      "Server backend tidak merespons dalam format API yang valid. Pastikan layanan backend sedang aktif."
    );
  }
  return payload as T;
}

export const api = {
  // Auth
  async getMe(): Promise<AuthUser> {
    if (IS_DEMO_MODE) return demoApi.getMe();
    const res = await requestJson<{ data: { user: AuthUser } }>("/api/v1/auth/me");
    return res.data.user;
  },
  async login(email: string, password: string): Promise<AuthUser> {
    if (IS_DEMO_MODE) return demoApi.login(email);
    const res = await requestJson<{ data: { user: AuthUser } }>("/api/v1/auth/login", {
      method: "POST",
      body: JSON.stringify({ email, password }),
    });
    return res.data.user;
  },
  async register(full_name: string, email: string, password: string): Promise<AuthUser> {
    if (IS_DEMO_MODE) return demoApi.register(full_name, email);
    const res = await requestJson<{ data: { user: AuthUser } }>("/api/v1/auth/register", {
      method: "POST",
      body: JSON.stringify({ full_name, email, password }),
    });
    return res.data.user;
  },
  async logout(): Promise<void> {
    if (IS_DEMO_MODE) return demoApi.logout();
    await requestJson("/api/v1/auth/logout", { method: "POST" });
  },

  // Reporter & general reports
  async createReport(formData: FormData): Promise<ReportItem> {
    if (IS_DEMO_MODE) return demoApi.createReport(formData);
    const res = await requestJson<{ data: ReportItem }>("/api/v1/reports", {
      method: "POST",
      body: formData,
    });
    return res.data;
  },
  async listReports(params: Record<string, string | number | boolean | undefined> = {}): Promise<{
    data: ReportItem[];
    meta: PaginationMeta;
  }> {
    if (IS_DEMO_MODE) return demoApi.listReports(params);
    const qs = new URLSearchParams();
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== "") qs.set(k, String(v));
    });
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return requestJson<{ data: ReportItem[]; meta: PaginationMeta }>(`/api/v1/reports${suffix}`);
  },
  async getReport(id: string): Promise<ReportItem> {
    if (IS_DEMO_MODE) return demoApi.getReport(id);
    const res = await requestJson<{ data: ReportItem }>(`/api/v1/reports/${encodeURIComponent(id)}`);
    return res.data;
  },
  async getReportHistory(id: string): Promise<StatusHistoryEntry[]> {
    if (IS_DEMO_MODE) return demoApi.getReportHistory(id);
    const res = await requestJson<{ data: StatusHistoryEntry[] }>(
      `/api/v1/reports/${encodeURIComponent(id)}/history`
    );
    return res.data;
  },
  async updateReportLocation(
    id: string,
    payload: {
      location_note?: string;
      latitude?: number;
      longitude?: number;
      gps_accuracy_m?: number;
    }
  ): Promise<ReportItem> {
    if (IS_DEMO_MODE) return demoApi.updateReportLocation(id, payload);
    const res = await requestJson<{ data: ReportItem }>(
      `/api/v1/reports/${encodeURIComponent(id)}/location`,
      {
        method: "PATCH",
        body: JSON.stringify(payload),
      }
    );
    return res.data;
  },
  async uploadBeforePhoto(reportId: string, file: File): Promise<AttachmentItem> {
    if (IS_DEMO_MODE) return demoApi.uploadBeforePhoto(reportId);
    const fd = new FormData();
    fd.append("file", file);
    const res = await requestJson<{ data: AttachmentItem }>(
      `/api/v1/reports/${encodeURIComponent(reportId)}/attachments/before`,
      { method: "POST", body: fd }
    );
    return res.data;
  },

  // Admin reports & classification
  async listAdminReports(
    params: Record<string, string | number | boolean | undefined> = {}
  ): Promise<{ data: ReportItem[]; meta: PaginationMeta }> {
    if (IS_DEMO_MODE) return demoApi.listAdminReports(params);
    const qs = new URLSearchParams();
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== "") qs.set(k, String(v));
    });
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return requestJson<{ data: ReportItem[]; meta: PaginationMeta }>(
      `/api/v1/admin/reports${suffix}`
    );
  },
  async adminSetClassification(
    reportId: string,
    payload: {
      location_category: LocationCategory;
      priority_score: number;
      reason: string;
    }
  ): Promise<ReportItem> {
    if (IS_DEMO_MODE) return demoApi.adminSetClassification(reportId, payload);
    const res = await requestJson<{ data: ReportItem }>(
      `/api/v1/admin/reports/${encodeURIComponent(reportId)}/classification`,
      {
        method: "PATCH",
        body: JSON.stringify(payload),
      }
    );
    return res.data;
  },
  async getClassificationChanges(reportId: string): Promise<ClassificationChangeEntry[]> {
    if (IS_DEMO_MODE) return demoApi.getClassificationChanges(reportId);
    const res = await requestJson<{ data: ClassificationChangeEntry[] }>(
      `/api/v1/admin/reports/${encodeURIComponent(reportId)}/classification-changes`
    );
    return res.data;
  },
  async adminRejectReport(reportId: string, reason: string): Promise<ReportItem> {
    if (IS_DEMO_MODE) return demoApi.adminRejectReport(reportId, reason);
    const res = await requestJson<{ data: ReportItem }>(
      `/api/v1/admin/reports/${encodeURIComponent(reportId)}/reject`,
      {
        method: "POST",
        body: JSON.stringify({ reason }),
      }
    );
    return res.data;
  },
  async adminReassignReport(reportId: string, reason: string): Promise<ReportItem> {
    if (IS_DEMO_MODE) return demoApi.adminReassignReport(reportId, reason);
    const res = await requestJson<{ data: ReportItem }>(
      `/api/v1/admin/reports/${encodeURIComponent(reportId)}/reassign`,
      {
        method: "POST",
        body: JSON.stringify({ reason }),
      }
    );
    return res.data;
  },
  async adminReopenReport(reportId: string, reason: string): Promise<ReportItem> {
    if (IS_DEMO_MODE) return demoApi.adminReopenReport(reportId, reason);
    const res = await requestJson<{ data: ReportItem }>(
      `/api/v1/admin/reports/${encodeURIComponent(reportId)}/reopen`,
      {
        method: "POST",
        body: JSON.stringify({ reason }),
      }
    );
    return res.data;
  },

  // Admin technician management
  async listTechnicians(
    params: Record<string, string | number | boolean | undefined> = {}
  ): Promise<{ data: TechnicianProfile[]; meta: PaginationMeta }> {
    if (IS_DEMO_MODE) return demoApi.listTechnicians();
    const qs = new URLSearchParams();
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== "") qs.set(k, String(v));
    });
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return requestJson<{ data: TechnicianProfile[]; meta: PaginationMeta }>(
      `/api/v1/admin/technicians${suffix}`
    );
  },
  async createTechnician(payload: {
    full_name: string;
    specialization: LocationCategory;
    is_active?: boolean;
  }): Promise<TechnicianProfile> {
    if (IS_DEMO_MODE) return demoApi.createTechnician(payload);
    const res = await requestJson<{ data: TechnicianProfile }>("/api/v1/admin/technicians", {
      method: "POST",
      body: JSON.stringify(payload),
    });
    return res.data;
  },
  async updateTechnician(
    id: string,
    payload: {
      full_name?: string;
      specialization?: LocationCategory;
      is_active?: boolean;
    }
  ): Promise<TechnicianProfile> {
    if (IS_DEMO_MODE) return demoApi.updateTechnician(id, payload);
    const res = await requestJson<{ data: TechnicianProfile }>(
      `/api/v1/admin/technicians/${encodeURIComponent(id)}`,
      {
        method: "PATCH",
        body: JSON.stringify(payload),
      }
    );
    return res.data;
  },
  async setTechnicianStatus(id: string, is_active: boolean): Promise<TechnicianProfile> {
    if (IS_DEMO_MODE) return demoApi.setTechnicianStatus(id, is_active);
    const res = await requestJson<{ data: TechnicianProfile }>(
      `/api/v1/admin/technicians/${encodeURIComponent(id)}/status`,
      {
        method: "PATCH",
        body: JSON.stringify({ is_active }),
      }
    );
    return res.data;
  },
  async deleteTechnician(id: string): Promise<void> {
    if (IS_DEMO_MODE) return demoApi.deleteTechnician(id);
    await requestJson(`/api/v1/admin/technicians/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },
  async createTechnicianLinkCode(id: string): Promise<TechnicianLinkCodeIssue> {
    if (IS_DEMO_MODE) return demoApi.createTechnicianLinkCode(id);
    const res = await requestJson<{ data: TechnicianLinkCodeIssue }>(
      `/api/v1/admin/technicians/${encodeURIComponent(id)}/link-code`,
      {
        method: "POST",
      }
    );
    return res.data;
  },
  async listTelegramGroups(): Promise<TelegramGroupItem[]> {
    if (IS_DEMO_MODE) return demoApi.listTelegramGroups();
    const res = await requestJson<{ data: TelegramGroupItem[] }>("/api/v1/admin/telegram-groups");
    return res.data || [];
  },
  async upsertTelegramGroup(payload: {
    chat_id: number;
    title: string;
    purpose: TelegramGroupPurpose;
    specialization?: LocationCategory;
    is_active?: boolean;
  }): Promise<TelegramGroupItem> {
    if (IS_DEMO_MODE) return demoApi.upsertTelegramGroup(payload);
    const res = await requestJson<{ data: TelegramGroupItem }>("/api/v1/admin/telegram-groups", {
      method: "POST",
      body: JSON.stringify(payload),
    });
    return res.data;
  },
  async updateTelegramGroup(
    id: string,
    payload: {
      title?: string;
      chat_id?: number;
      is_active?: boolean;
    }
  ): Promise<TelegramGroupItem> {
    if (IS_DEMO_MODE) return demoApi.updateTelegramGroup(id, payload);
    const res = await requestJson<{ data: TelegramGroupItem }>(
      `/api/v1/admin/telegram-groups/${encodeURIComponent(id)}`,
      {
        method: "PATCH",
        body: JSON.stringify(payload),
      }
    );
    return res.data;
  },

  // Admin SLA 24/7 compliance summary
  async getAdminSLASummary(
    params: { from?: string; to?: string } = {}
  ): Promise<SLASummary> {
    if (IS_DEMO_MODE) return demoApi.getAdminSLASummary();
    const qs = new URLSearchParams();
    if (params.from) qs.set("from", params.from);
    if (params.to) qs.set("to", params.to);
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    const res = await requestJson<{ data: SLASummary }>(`/api/v1/admin/sla/summary${suffix}`);
    return res.data;
  },

  // Authenticated user-scoped in-app notifications ([D-16])
  async listNotifications(
    params: { unread_only?: boolean; page?: number; page_size?: number } = {}
  ): Promise<{ data: InAppNotificationItem[]; meta: InAppNotificationMeta }> {
    if (IS_DEMO_MODE) return demoApi.listNotifications(params);
    const qs = new URLSearchParams();
    if (params.unread_only) qs.set("unread_only", "true");
    if (params.page) qs.set("page", String(params.page));
    if (params.page_size) qs.set("page_size", String(params.page_size));
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return requestJson<{ data: InAppNotificationItem[]; meta: InAppNotificationMeta }>(
      `/api/v1/notifications${suffix}`
    );
  },
  async markNotificationRead(id: string): Promise<InAppNotificationItem> {
    if (IS_DEMO_MODE) return demoApi.markNotificationRead(id);
    const res = await requestJson<{ data: InAppNotificationItem }>(
      `/api/v1/notifications/${encodeURIComponent(id)}/read`,
      {
        method: "POST",
      }
    );
    return res.data;
  },
};
