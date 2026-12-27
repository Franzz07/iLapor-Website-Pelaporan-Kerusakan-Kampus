import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { demoApi, resetDemoStore, setDemoRole } from "../src/lib/demo-data.ts";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const frontendRoot = path.resolve(__dirname, "..");
const repoRoot = path.resolve(frontendRoot, "..");

test("1. Mode demo sepenuhnya terisolasi: seluruh operasi demoApi tidak pernah memanggil fetch()", async () => {
  resetDemoStore();

  const originalFetch = globalThis.fetch;
  let fetchCalls = 0;
  globalThis.fetch = async () => {
    fetchCalls += 1;
    throw new Error("fetch() tidak boleh dipanggil pada mode demo");
  };

  try {
    setDemoRole("REPORTER");
    const reporter = await demoApi.getMe();
    assert.equal(reporter.role, "REPORTER");
    assert.match(reporter.full_name, /Contoh|Pratinjau/i);

    const initialList = await demoApi.listReports();
    assert.ok(initialList.data.length >= 3);
    assert.ok(initialList.data.every((r) => r.ticket_code.startsWith("CONTOH-")));

    const fd = new FormData();
    fd.append("description", "AC ruang kelas 205 tidak dingin sama sekali saat jam kuliah");
    fd.append("location_category", "CLASSROOM");
    fd.append("location_note", "Gedung GKU Lt. 2 Ruang 205");
    fd.append("latitude", "-6.9731");
    fd.append("longitude", "107.6302");
    fd.append("gps_accuracy_m", "15");
    const created = await demoApi.createReport(fd);
    assert.match(created.ticket_code, /^CONTOH-/);

    const detail = await demoApi.getReport(created.id);
    assert.equal(detail.id, created.id);
    const hist = await demoApi.getReportHistory(created.id);
    assert.ok(hist.length >= 1);

    const notifs = await demoApi.listNotifications();
    assert.ok(notifs.data.length >= 1);
    const unreadNotif = notifs.data.find((n) => !n.read_at);
    assert.ok(unreadNotif);
    const readNotif = await demoApi.markNotificationRead(unreadNotif.id);
    assert.ok(readNotif.read_at);

    setDemoRole("ADMIN");
    const admin = await demoApi.getMe();
    assert.equal(admin.role, "ADMIN");

    const slaSummary = await demoApi.getAdminSLASummary();
    assert.ok(slaSummary.total_reports >= initialList.data.length + 1);

    const breached = await demoApi.listAdminReports({ sla_breached: true });
    assert.ok(breached.data.length >= 1);

    const updatedClass = await demoApi.adminSetClassification("demo-rep-004", {
      location_category: "PUBLIC_INFRASTRUCTURE",
      priority_score: 5,
      reason: "Pengujian simulasi penetapan klasifikasi",
    });
    assert.equal(updatedClass.status, "DISPATCHED");
    assert.equal(updatedClass.priority_score, 5);

    const changes = await demoApi.getClassificationChanges("demo-rep-004");
    assert.ok(changes.length >= 1);

    const tech = await demoApi.createTechnician({
      full_name: "Teknisi Simulasi Baru",
      specialization: "CLASSROOM",
    });
    const codeIssue = await demoApi.createTechnicianLinkCode(tech.id);
    assert.match(codeIssue.code, /^DEMO-/);

    const savedGroup = await demoApi.upsertTelegramGroup({
      chat_id: -100999888777,
      title: "Grup Simulasi Uji",
      purpose: "TECHNICIAN_GROUP",
      specialization: "CLASSROOM",
      is_active: true,
    });
    assert.equal(savedGroup.chat_id, -100999888777);

    await demoApi.deleteTechnician(tech.id);
    assert.equal(fetchCalls, 0, "Mode demo tidak boleh memanggil fetch() sama sekali");
  } finally {
    globalThis.fetch = originalFetch;
    resetDemoStore();
  }
});

test("2. resetDemoStore() mengembalikan data simulasi in-memory ke kondisi awal", async () => {
  resetDemoStore();
  const before = await demoApi.listReports();
  const fd = new FormData();
  fd.append("description", "Kerusakan sementara yang seharusnya hilang setelah reset");
  fd.append("location_category", "CLASSROOM");
  await demoApi.createReport(fd);

  const afterCreate = await demoApi.listReports();
  assert.equal(afterCreate.data.length, before.data.length + 1);

  resetDemoStore();
  const afterReset = await demoApi.listReports();
  assert.equal(afterReset.data.length, before.data.length);
});

test("3. Setiap method pada api.ts memiliki guard IS_DEMO_MODE dan handler BACKEND_UNAVAILABLE", () => {
  const apiSource = fs.readFileSync(path.join(frontendRoot, "src/lib/api.ts"), "utf8");

  assert.match(apiSource, /export const IS_DEMO_MODE = process\.env\.NEXT_PUBLIC_DEMO_MODE === "true"/);
  assert.match(apiSource, /export function isBackendUnavailableError/);
  assert.match(apiSource, /"BACKEND_UNAVAILABLE"/);

  const apiObjStart = apiSource.indexOf("export const api = {");
  assert.ok(apiObjStart >= 0, "export const api tidak ditemukan");
  const apiObjBody = apiSource.slice(apiObjStart);

  const methodNames = [...apiObjBody.matchAll(/async\s+([a-zA-Z0-9_]+)\s*\(/g)].map((m) => m[1]);
  assert.ok(methodNames.length >= 20, `Jumlah method api.ts terlalu sedikit: ${methodNames.length}`);

  for (const name of methodNames) {
    const pattern = new RegExp(`async\\s+${name}\\s*\\([\\s\\S]*?if\\s*\\(IS_DEMO_MODE\\)\\s*return\\s+demoApi\\.${name}\\(`);
    assert.match(
      apiObjBody,
      pattern,
      `Method api.${name}() wajib langsung diarahkan ke demoApi.${name}() saat IS_DEMO_MODE aktif`
    );
  }
});

test("4. Konfigurasi Netlify static export dan Next.js bebas URL localhost/ngrok serta menjaga mode standalone lokal", () => {
  const netlifyToml = fs.readFileSync(path.join(repoRoot, "netlify.toml"), "utf8");
  assert.match(netlifyToml, /base\s*=\s*"frontend"/);
  assert.match(netlifyToml, /command\s*=\s*"npm run build"/);
  assert.match(netlifyToml, /publish\s*=\s*"out"/);
  assert.doesNotMatch(netlifyToml, /@netlify\/plugin-nextjs/);

  const nextConfig = fs.readFileSync(path.join(frontendRoot, "next.config.ts"), "utf8");
  assert.match(nextConfig, /process\.env\.NETLIFY === "true"/);
  assert.match(nextConfig, /output:\s*"export"/);
  assert.match(nextConfig, /trailingSlash:\s*true/);
  assert.match(nextConfig, /output:\s*"standalone"/);

  // Pastikan tidak ada URL localhost atau ngrok tertanam di frontend/src
  const srcDir = path.join(frontendRoot, "src");
  const stack = [srcDir];
  while (stack.length > 0) {
    const current = stack.pop();
    for (const entry of fs.readdirSync(current, { withFileTypes: true })) {
      const fullPath = path.join(current, entry.name);
      if (entry.isDirectory()) {
        stack.push(fullPath);
      } else if (/\.(ts|tsx|js|mjs)$/.test(entry.name)) {
        const content = fs.readFileSync(fullPath, "utf8");
        assert.doesNotMatch(
          content,
          /https?:\/\/(localhost|127\.0\.0\.1)|ngrok/i,
          `URL localhost/ngrok ditemukan di ${fullPath}`
        );
      }
    }
  }
});
