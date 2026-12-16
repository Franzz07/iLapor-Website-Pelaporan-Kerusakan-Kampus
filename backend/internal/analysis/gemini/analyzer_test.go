package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ilapor/backend/internal/analysis"
	"ilapor/backend/internal/attachment"
	"ilapor/backend/internal/jobs"
	"ilapor/backend/internal/report"
	"ilapor/backend/internal/storage"
)

func buildGeminiHTTPResponse(text string, modelVersion string) map[string]any {
	if modelVersion == "" {
		modelVersion = "gemini-3.8-flash-001"
	}
	return map[string]any{
		"responseId":   "resp-test-001",
		"modelVersion": modelVersion,
		"candidates": []map[string]any{
			{
				"index":        0,
				"finishReason": "STOP",
				"content": map[string]any{
					"role": "model",
					"parts": []map[string]any{
						{"text": text},
					},
				},
			},
		},
		"usageMetadata": map[string]any{
			"promptTokenCount":     120,
			"candidatesTokenCount": 48,
			"thoughtsTokenCount":   12,
			"totalTokenCount":      180,
		},
	}
}

func makeTinyJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 200, G: 30, B: 30, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encode tiny jpeg: %v", err)
	}
	return buf.Bytes()
}

func TestGeminiAnalyzerMultimodalAndTextOnly(t *testing.T) {
	ctx := context.Background()

	t.Run("multimodal_with_photos_skips_video_and_excludes_pii", func(t *testing.T) {
		var capturedPath string
		var capturedAPIKey string
		var capturedBody map[string]any

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capturedPath = r.URL.Path
			capturedAPIKey = r.Header.Get("x-goog-api-key")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &capturedBody)

			outJSON := `{"damage_summary":"Unit AC ruang kuliah 3.04 mati total dan bocor menetes ke meja kuliah.","location_category":"CLASSROOM","priority_score":4,"priority_reason":"Fasilitas utama ruang kelas tidak berfungsi dan mengganggu kegiatan perkuliahan."}`
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(buildGeminiHTTPResponse(outJSON, "gemini-3.8-flash"))
		}))
		defer srv.Close()

		az := NewAnalyzer(Config{
			APIKey:     "test-only-key-non-secret",
			Model:      "gemini-3.8-flash",
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})

		jpg := makeTinyJPEG(t)
		pngHeader := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00}
		mp4Fake := []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}

		res, err := az.Analyze(ctx, analysis.Input{
			ReportID:     "20000000-0000-4000-8000-000000000001",
			Description:  "AC ruang kuliah 3.04 mati total dan meneteskan air ke kursi mahasiswa.",
			LocationNote: "Gedung TULT Lantai 3 Ruang 0304",
			Photos: []analysis.PhotoInput{
				{MimeType: attachment.MimeJPEG, Data: jpg},
				{MimeType: attachment.MimePNG, Data: pngHeader},
				{MimeType: attachment.MimeMP4, Data: mp4Fake}, // Must be skipped!
			},
		})
		if err != nil {
			t.Fatalf("Analyze unexpected error: %v", err)
		}

		if !strings.Contains(capturedPath, "models/gemini-3.8-flash:generateContent") {
			t.Fatalf("unexpected request path: %q", capturedPath)
		}
		if capturedAPIKey != "test-only-key-non-secret" {
			t.Fatalf("unexpected x-goog-api-key header: %q", capturedAPIKey)
		}

		// Verify systemInstruction includes Priority 1 vs Priority 2 distinction
		sysInst, _ := json.Marshal(capturedBody["systemInstruction"])
		if !strings.Contains(string(sysInst), "Prioritas 1") || !strings.Contains(string(sysInst), "Prioritas 2") {
			t.Fatalf("systemInstruction missing Priority 1/2 rubric: %s", string(sysInst))
		}

		// Verify contents parts: 2 inlineData images + 1 text prompt, 0 video parts, 0 PII fields
		contents, ok := capturedBody["contents"].([]any)
		if !ok || len(contents) != 1 {
			t.Fatalf("expected 1 content entry, got %#v", capturedBody["contents"])
		}
		parts, _ := contents[0].(map[string]any)["parts"].([]any)
		if len(parts) != 3 {
			t.Fatalf("expected 3 parts (2 images + 1 text, video skipped), got %d: %#v", len(parts), parts)
		}
		rawContentsBytes, _ := json.Marshal(contents)
		rawContentsStr := string(rawContentsBytes)
		if strings.Contains(rawContentsStr, "video/mp4") {
			t.Fatalf("video/mp4 must never be sent to Gemini: %s", rawContentsStr)
		}
		if !strings.Contains(rawContentsStr, "jumlah_foto_bukti: 2") {
			t.Fatalf("expected jumlah_foto_bukti: 2 in user prompt, got %s", rawContentsStr)
		}
		for _, forbiddenPII := range []string{"reporter_id", "email", "full_name", "@"} {
			if strings.Contains(strings.ToLower(rawContentsStr), forbiddenPII) {
				t.Fatalf("prompt unexpectedly contains PII marker %q", forbiddenPII)
			}
		}

		if res.Provider != analysis.ProviderGemini || res.LocationCategory != report.CategoryClassroom || res.PriorityScore != 4 {
			t.Fatalf("unexpected classification result: %+v", res)
		}
		if strings.Contains(string(res.RawResponse), "test-only-key-non-secret") {
			t.Fatal("RawResponse must never contain API key")
		}
	})

	t.Run("text_only_without_photos_and_category_alias", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), "jumlah_foto_bukti: 0") {
				t.Errorf("expected jumlah_foto_bukti: 0 in request body: %s", string(raw))
			}
			// Also test fallback alias "category" accepted and validated cleanly
			outJSON := "```json\n{\"damage_summary\":\"Ada pengguna terjebak di dalam lift gedung rektorat lantai 4.\",\"category\":\"PUBLIC_INFRASTRUCTURE\",\"priority_score\":5,\"priority_reason\":\"Kondisi darurat keselamatan pengguna fasilitas umum yang terjebak di lift.\"}\n```"
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(buildGeminiHTTPResponse(outJSON, "gemini-3.8-flash"))
		}))
		defer srv.Close()

		az := NewAnalyzer(Config{
			APIKey:     "test-key",
			Model:      "gemini-3.8-flash",
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		res, err := az.Analyze(ctx, analysis.Input{
			ReportID:     "20000000-0000-4000-8000-000000000002",
			Description:  "Lift gedung rektorat macet di lantai 4, ada 2 mahasiswa terjebak di dalam.",
			LocationNote: "Lift Utama Gedung Rektorat",
		})
		if err != nil {
			t.Fatalf("Analyze text-only failed: %v", err)
		}
		if res.LocationCategory != report.CategoryPublicInfrastructure || res.PriorityScore != 5 {
			t.Fatalf("got (%s, P%d), want (PUBLIC_INFRASTRUCTURE, P5)", res.LocationCategory, res.PriorityScore)
		}
	})
}

func TestGeminiAnalyzerValidationRejectsInvalidOutputs(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name         string
		responseText string
	}{
		{
			name:         "invalid_json",
			responseText: "Maaf saya gagal mengembalikan objek JSON {rusak",
		},
		{
			name:         "unknown_category",
			responseText: `{"damage_summary":"Lampu area parkir motor mati.","location_category":"PARKING_AREA","priority_score":3,"priority_reason":"Mengganggu penerangan malam hari."}`,
		},
		{
			name:         "priority_below_1",
			responseText: `{"damage_summary":"Cat tembok sedikit kusam.","location_category":"CLASSROOM","priority_score":0,"priority_reason":"Hanya masalah estetika ringan."}`,
		},
		{
			name:         "priority_above_5",
			responseText: `{"damage_summary":"Korsleting panel listrik utama.","location_category":"PUBLIC_INFRASTRUCTURE","priority_score":6,"priority_reason":"Bahaya kebakaran gedung utama."}`,
		},
		{
			name:         "missing_priority_score_never_defaults_to_3",
			responseText: `{"damage_summary":"Kursi kuliah goyang satu unit.","location_category":"CLASSROOM","priority_reason":"Komponen pendukung kursi longgar."}`,
		},
		{
			name:         "summary_too_short",
			responseText: `{"damage_summary":"AC","location_category":"CLASSROOM","priority_score":4,"priority_reason":"AC mati total saat jam kuliah berlangsung."}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(buildGeminiHTTPResponse(tc.responseText, "gemini-3.8-flash"))
			}))
			defer srv.Close()

			az := NewAnalyzer(Config{
				APIKey:     "test-key",
				BaseURL:    srv.URL,
				HTTPClient: srv.Client(),
			})
			_, err := az.Analyze(ctx, analysis.Input{
				ReportID:    "20000000-0000-4000-8000-000000000003",
				Description: "Deskripsi laporan pengujian validasi output Gemini.",
			})
			if !errors.Is(err, analysis.ErrInvalidAIOutput) {
				t.Fatalf("expected ErrInvalidAIOutput, got %v", err)
			}
		})
	}
}

func TestGeminiAnalyzerConfigAndHTTPErrorClassification(t *testing.T) {
	ctx := context.Background()

	t.Run("empty_api_key_returns_ErrMissingAPIKey_without_crash_or_network_call", func(t *testing.T) {
		t.Setenv("GEMINI_API_KEY", "ambient-env-should-not-bypass-explicit-empty-config")
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		az := NewAnalyzer(Config{
			APIKey:  "   ",
			BaseURL: srv.URL,
		})
		_, err := az.Analyze(ctx, analysis.Input{
			ReportID:    "20000000-0000-4000-8000-000000000010",
			Description: "Lampu ruang kelas padam.",
		})
		if !errors.Is(err, analysis.ErrMissingAPIKey) {
			t.Fatalf("expected ErrMissingAPIKey, got %v", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 HTTP calls when API key is empty, got %d", hits.Load())
		}
	})

	t.Run("http_401_permanent_auth_error_single_attempt_no_secret_leak", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"API key AIzaSyFakeKeyInBody not valid","status":"UNAUTHENTICATED"}}`))
		}))
		defer srv.Close()

		az := NewAnalyzer(Config{
			APIKey:     "AIzaSyFakeKeyInBody",
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		_, err := az.Analyze(ctx, analysis.Input{
			ReportID:    "20000000-0000-4000-8000-000000000011",
			Description: "Papan tulis retak.",
		})
		if !errors.Is(err, analysis.ErrProviderAuth) {
			t.Fatalf("expected ErrProviderAuth for HTTP 401, got %v", err)
		}
		if strings.Contains(err.Error(), "AIzaSyFakeKeyInBody") {
			t.Fatalf("error leaked API key: %q", err.Error())
		}
		if hits.Load() != 1 {
			t.Fatalf("expected SDK to perform exactly 1 HTTP request on 401, got %d", hits.Load())
		}
	})

	t.Run("http_403_permanent_auth_error_sanitized", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Generative Language API has not been used in project","status":"PERMISSION_DENIED"}}`))
		}))
		defer srv.Close()

		az := NewAnalyzer(Config{
			APIKey:     "AIzaSyDummyForbiddenKey",
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		_, err := az.Analyze(ctx, analysis.Input{
			ReportID:    "20000000-0000-4000-8000-000000000012",
			Description: "Pipa wastafel bocor.",
		})
		if !errors.Is(err, analysis.ErrProviderAuth) {
			t.Fatalf("expected ErrProviderAuth for HTTP 403, got %v", err)
		}
		if strings.Contains(err.Error(), "AIzaSyDummyForbiddenKey") {
			t.Fatalf("error leaked API key: %q", err.Error())
		}
		if hits.Load() != 1 {
			t.Fatalf("expected 1 HTTP request on 403, got %d", hits.Load())
		}
	})

	t.Run("timeout_returns_context_DeadlineExceeded", func(t *testing.T) {
		unblockSrv := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-unblockSrv:
			case <-r.Context().Done():
			}
		}))
		defer func() {
			close(unblockSrv)
			srv.Close()
		}()

		az := NewAnalyzer(Config{
			APIKey:     "test-key",
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		shortCtx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
		defer cancel()

		_, err := az.Analyze(shortCtx, analysis.Input{
			ReportID:    "20000000-0000-4000-8000-000000000013",
			Description: "Proyektor mati.",
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded on timeout, got %v", err)
		}
	})

	t.Run("http_429_rate_limit_parses_RetryAfter_seconds_and_http_date", func(t *testing.T) {
		fixedNow := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)

		// Case A: Delay-seconds Retry-After: 45
		var hits atomic.Int32
		srvSec := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Retry-After", "45")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"message":"Resource has been exhausted","status":"RESOURCE_EXHAUSTED"}}`))
		}))
		defer srvSec.Close()

		azSec := NewAnalyzer(Config{
			APIKey:     "test-key",
			BaseURL:    srvSec.URL,
			HTTPClient: srvSec.Client(),
			NowFunc:    func() time.Time { return fixedNow },
		})
		_, err := azSec.Analyze(ctx, analysis.Input{
			ReportID:    "20000000-0000-4000-8000-000000000014",
			Description: "Korsleting saklar lampu.",
		})
		if !errors.Is(err, analysis.ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited, got %v", err)
		}
		var raErr *analysis.RetryAfterError
		if !errors.As(err, &raErr) || raErr.RetryAfter != 45*time.Second {
			t.Fatalf("expected RetryAfter=45s, got %#v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected SDK retry disabled (1 HTTP call on 429), got %d", hits.Load())
		}

		// Case B: HTTP-date Retry-After (fixedNow + 55s)
		srvDate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", fixedNow.Add(55*time.Second).Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srvDate.Close()

		azDate := NewAnalyzer(Config{
			APIKey:     "test-key",
			BaseURL:    srvDate.URL,
			HTTPClient: srvDate.Client(),
			NowFunc:    func() time.Time { return fixedNow },
		})
		_, errDate := azDate.Analyze(ctx, analysis.Input{
			ReportID:    "20000000-0000-4000-8000-000000000015",
			Description: "Keran air bocor.",
		})
		var raDate *analysis.RetryAfterError
		if !errors.As(errDate, &raDate) || raDate.RetryAfter != 55*time.Second {
			t.Fatalf("expected RetryAfter=55s from HTTP-date, got %#v", errDate)
		}
	})

	t.Run("http_503_returns_retryable_ErrProviderUnavailable_single_attempt", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":503,"message":"Model overloaded","status":"UNAVAILABLE"}}`))
		}))
		defer srv.Close()

		az := NewAnalyzer(Config{
			APIKey:     "test-key",
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		_, err := az.Analyze(ctx, analysis.Input{
			ReportID:    "20000000-0000-4000-8000-000000000016",
			Description: "Plafon koridor bocor.",
		})
		if !errors.Is(err, analysis.ErrProviderUnavailable) {
			t.Fatalf("expected ErrProviderUnavailable on 503, got %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected SDK retry disabled (1 HTTP call on 503), got %d", hits.Load())
		}
	})
}

// Minimal in-memory runner harness to verify GeminiAnalyzer + analysis.Runner end-to-end policies.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type testQueue struct {
	mu   sync.Mutex
	clk  *testClock
	jobs []jobs.Job
}

func (q *testQueue) Enqueue(_ context.Context, in jobs.EnqueueInput) (bool, jobs.Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	b, _ := json.Marshal(in.Payload)
	maxAtt := in.MaxAttempts
	if maxAtt <= 0 {
		maxAtt = 3
	}
	now := q.clk.Now()
	j := jobs.Job{
		ID:          fmt.Sprintf("job-%d", len(q.jobs)+1),
		Type:        jobs.TypeAIAnalysis,
		Payload:     b,
		Status:      jobs.StatusQueued,
		MaxAttempts: maxAtt,
		RunAt:       now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	q.jobs = append(q.jobs, j)
	return true, j, nil
}

func (q *testQueue) ClaimNext(_ context.Context, _ string, workerID string, lease time.Duration) (jobs.Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.clk.Now()
	for i := range q.jobs {
		j := &q.jobs[i]
		if j.Status == jobs.StatusQueued && !j.RunAt.After(now) {
			j.Status = jobs.StatusProcessing
			j.Attempts++
			w := workerID
			j.LockedBy = &w
			j.LockedAt = &now
			exp := now.Add(lease)
			j.LeaseExpiresAt = &exp
			j.UpdatedAt = now
			return *j, nil
		}
	}
	return jobs.Job{}, jobs.ErrNoJobAvailable
}

func (q *testQueue) Complete(_ context.Context, jobID string, workerID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.jobs {
		j := &q.jobs[i]
		if j.ID == jobID && j.Status == jobs.StatusProcessing && j.LockedBy != nil && *j.LockedBy == workerID {
			j.Status = jobs.StatusDone
			j.LockedBy = nil
			j.LockedAt = nil
			j.LeaseExpiresAt = nil
			return nil
		}
	}
	return jobs.ErrJobLeaseLost
}

func (q *testQueue) FailOrRetry(_ context.Context, jobID string, workerID string, permanent bool, errMsg string, retryBase, retryMax time.Duration) (bool, jobs.Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.clk.Now()
	for i := range q.jobs {
		j := &q.jobs[i]
		if j.ID == jobID && j.Status == jobs.StatusProcessing && j.LockedBy != nil && *j.LockedBy == workerID {
			safe := jobs.SanitizeErrorMessage(errMsg)
			j.LastError = &safe
			j.LockedBy = nil
			j.LockedAt = nil
			j.LeaseExpiresAt = nil
			j.UpdatedAt = now
			if permanent || j.Attempts >= j.MaxAttempts {
				j.Status = jobs.StatusFailed
				return true, *j, nil
			}
			j.Status = jobs.StatusQueued
			j.RunAt = now.Add(jobs.ComputeBackoff(j.Attempts, retryBase, retryMax))
			return false, *j, nil
		}
	}
	return false, jobs.Job{}, jobs.ErrJobLeaseLost
}

func (q *testQueue) ReapStuck(_ context.Context, _ int, _, _ time.Duration) ([]jobs.ReapedJob, error) {
	return nil, nil
}

func (q *testQueue) GetByID(_ context.Context, jobID string) (jobs.Job, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, j := range q.jobs {
		if j.ID == jobID {
			return j, nil
		}
	}
	return jobs.Job{}, jobs.ErrJobNotFound
}

type testStore struct {
	mu       sync.Mutex
	reports  map[string]report.Report
	attempts []analysis.AttemptRecord
}

func newTestStore() *testStore {
	return &testStore{reports: make(map[string]report.Report)}
}

func (s *testStore) LoadReportForAnalysis(_ context.Context, reportID string) (analysis.ReportSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep, ok := s.reports[reportID]
	if !ok {
		return analysis.ReportSnapshot{}, report.ErrReportNotFound
	}
	snap := analysis.ReportSnapshot{
		ID:             rep.ID,
		Description:    rep.Description,
		Status:         rep.Status,
		AIStatus:       rep.AIStatus,
		CategorySource: rep.CategorySource,
		PrioritySource: rep.PrioritySource,
	}
	if rep.LocationNote != nil {
		snap.LocationNote = *rep.LocationNote
	}
	for _, att := range rep.Attachments {
		if att.Kind == attachment.KindBefore && attachment.IsImageMime(att.MimeType) {
			snap.BeforePhotos = append(snap.BeforePhotos, analysis.BeforePhotoRef{
				StorageKey: att.StorageKey,
				MimeType:   att.MimeType,
			})
		}
	}
	return snap, nil
}

func (s *testStore) MarkReportAIProcessing(_ context.Context, reportID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rep, ok := s.reports[reportID]; ok && rep.Status == report.StatusSubmitted {
		rep.AIStatus = report.AIStatusProcessing
		s.reports[reportID] = rep
	}
	return nil
}

func (s *testStore) SaveAnalysisAttempt(_ context.Context, rec analysis.AttemptRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.attempts {
		if s.attempts[i].ReportID == rec.ReportID && s.attempts[i].Attempt == rec.Attempt {
			s.attempts[i] = rec
			return nil
		}
	}
	s.attempts = append(s.attempts, rec)
	return nil
}

func (s *testStore) ApplyAIClassification(_ context.Context, in report.AIClassificationInput) (bool, report.Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := s.reports[in.ReportID]
	if rep.Status != report.StatusSubmitted || rep.CategorySource != nil || rep.PrioritySource != nil {
		return false, rep, nil
	}
	src := report.SourceAI
	cat := in.LocationCategory
	prio := in.PriorityScore
	sum := in.DamageSummary
	rea := in.PriorityReason
	rep.Status = report.StatusDispatched
	rep.AIStatus = report.AIStatusCompleted
	rep.LocationCategory = &cat
	rep.CategorySource = &src
	rep.PriorityScore = &prio
	rep.PrioritySource = &src
	rep.DamageSummary = &sum
	rep.PriorityReason = &rea
	s.reports[in.ReportID] = rep
	return true, rep, nil
}

func (s *testStore) MarkNeedsReview(_ context.Context, reportID string, _ string) (bool, report.Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep := s.reports[reportID]
	if rep.Status != report.StatusSubmitted || rep.CategorySource != nil || rep.PrioritySource != nil {
		return false, rep, nil
	}
	rep.Status = report.StatusNeedsReview
	rep.AIStatus = report.AIStatusFailed
	s.reports[reportID] = rep
	return true, rep, nil
}

func TestGeminiRunnerPermanentAndRetryPoliciesEndToEnd(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	// 1. Empty API key + HTTP 401 + HTTP 403 -> permanent failure (0 retries, immediate NEEDS_REVIEW), worker stays alive
	for _, tc := range []struct {
		name           string
		apiKey         string
		httpStatus     int
		wantErrCode    string
		expectHTTPCall bool
	}{
		{name: "empty_api_key_no_retry_immediate_needs_review", apiKey: "", wantErrCode: analysis.ErrCodeConfig, expectHTTPCall: false},
		{name: "http_401_no_retry_immediate_needs_review", apiKey: "bad-key", httpStatus: http.StatusUnauthorized, wantErrCode: analysis.ErrCodeAuth, expectHTTPCall: true},
		{name: "http_403_no_retry_immediate_needs_review", apiKey: "forbidden-key", httpStatus: http.StatusForbidden, wantErrCode: analysis.ErrCodeAuth, expectHTTPCall: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var job1Calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				// Let second job succeed when testing 401/403 recovery on subsequent job if server switches
				if strings.Contains(string(raw), "LAPORAN_KEDUA_SUKSES") {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(buildGeminiHTTPResponse(
						`{"damage_summary":"Cat dinding kelas mengelupas kecil.","location_category":"CLASSROOM","priority_score":1,"priority_reason":"Kerusakan kosmetik murni tanpa dampak fungsi kelas."}`,
						"gemini-3.8-flash",
					))
					return
				}
				job1Calls.Add(1)
				w.WriteHeader(tc.httpStatus)
				_, _ = w.Write([]byte(`{"error":{"message":"auth denied"}}`))
			}))
			defer srv.Close()

			clk := &testClock{now: time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)}
			q := &testQueue{clk: clk}
			st := newTestStore()

			rep1 := "30000000-0000-4000-8000-000000000001"
			rep2 := "30000000-0000-4000-8000-000000000002"
			st.reports[rep1] = report.Report{ID: rep1, Description: "AC kelas mati total.", Status: report.StatusSubmitted, AIStatus: report.AIStatusPending}
			st.reports[rep2] = report.Report{ID: rep2, Description: "LAPORAN_KEDUA_SUKSES: Cat dinding mengelupas.", Status: report.StatusSubmitted, AIStatus: report.AIStatusPending}

			_, j1, _ := q.Enqueue(ctx, jobs.EnqueueInput{Payload: map[string]string{"report_id": rep1}, MaxAttempts: 3})
			_, j2, _ := q.Enqueue(ctx, jobs.EnqueueInput{Payload: map[string]string{"report_id": rep2}, MaxAttempts: 3})

			az := NewAnalyzer(Config{
				APIKey:     tc.apiKey,
				Model:      "gemini-3.8-flash",
				BaseURL:    srv.URL,
				HTTPClient: srv.Client(),
			})
			runner := analysis.NewRunner(q, st, st, az, nil, clk, logger, analysis.RunnerConfig{
				WorkerID:      "worker-perm-test",
				Provider:      analysis.ProviderGemini,
				Model:         az.Model(),
				PromptVersion: az.PromptVersion(),
				RetryBase:     10 * time.Second,
				RetryMax:      120 * time.Second,
			})

			// Process job 1 -> must fail permanently on Attempt 1 (NOT re-queued!)
			processed, err := runner.ProcessNext(ctx)
			if err != nil || !processed {
				t.Fatalf("ProcessNext job1: processed=%v err=%v", processed, err)
			}

			gotJ1, _ := q.GetByID(ctx, j1.ID)
			if gotJ1.Status != jobs.StatusFailed || gotJ1.Attempts != 1 || gotJ1.LockedBy != nil {
				t.Fatalf("expected job1 permanently FAILED at attempt 1 with nil lock, got status=%s attempts=%d locked_by=%v",
					gotJ1.Status, gotJ1.Attempts, gotJ1.LockedBy)
			}
			gotRep1 := st.reports[rep1]
			if gotRep1.Status != report.StatusNeedsReview || gotRep1.LocationCategory != nil || gotRep1.PriorityScore != nil {
				t.Fatalf("expected rep1 immediately NEEDS_REVIEW with NULL classification, got %+v", gotRep1)
			}
			if len(st.attempts) != 1 || st.attempts[0].ErrorCode == nil || *st.attempts[0].ErrorCode != tc.wantErrCode {
				t.Fatalf("expected ai_analyses attempt 1 error_code=%s, got %+v", tc.wantErrCode, st.attempts)
			}
			if tc.expectHTTPCall && job1Calls.Load() != 1 {
				t.Fatalf("expected 1 HTTP call for job1, got %d", job1Calls.Load())
			}

			// Worker stays alive and processes job 2 immediately without hanging or reprocessing job 1!
			processed2, err2 := runner.ProcessNext(ctx)
			if err2 != nil || !processed2 {
				t.Fatalf("worker failed to stay alive for job2: processed=%v err=%v", processed2, err2)
			}
			gotJ2, _ := q.GetByID(ctx, j2.ID)
			if tc.apiKey == "" {
				if gotJ2.Status != jobs.StatusFailed || st.reports[rep2].Status != report.StatusNeedsReview {
					t.Fatalf("expected job2 also cleanly moved to NEEDS_REVIEW when key empty, got job=%s rep=%s", gotJ2.Status, st.reports[rep2].Status)
				}
			} else {
				if gotJ2.Status != jobs.StatusDone || st.reports[rep2].Status != report.StatusDispatched {
					t.Fatalf("expected job2 DONE and rep2 DISPATCHED, got job=%s rep=%s", gotJ2.Status, st.reports[rep2].Status)
				}
			}

			// Advancing clock must NOT re-claim permanently failed job 1
			clk.Advance(10 * time.Minute)
			reclaimed, err3 := runner.ProcessNext(ctx)
			if err3 != nil || reclaimed {
				t.Fatalf("permanently failed job must never be reprocessed, got reclaimed=%v err=%v", reclaimed, err3)
			}
		})
	}

	// 2. HTTP 429 honors Retry-After (45s > RetryBase=10s) and succeeds on retry #2
	t.Run("http_429_honors_RetryAfter_delay_then_succeeds_on_retry", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			if n == 1 {
				w.Header().Set("Retry-After", "45")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"code":429,"message":"Rate limited"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(buildGeminiHTTPResponse(
				`{"damage_summary":"Satu kursi kuliah agak goyang di bagian sandaran.","location_category":"CLASSROOM","priority_score":2,"priority_reason":"Kerusakan ringan pada komponen pendukung, fungsi utama ruang kelas tetap berjalan."}`,
				"gemini-3.8-flash",
			))
		}))
		defer srv.Close()

		start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
		clk := &testClock{now: start}
		q := &testQueue{clk: clk}
		st := newTestStore()

		repID := "30000000-0000-4000-8000-000000000010"
		st.reports[repID] = report.Report{ID: repID, Description: "Satu kursi kuliah goyang.", Status: report.StatusSubmitted, AIStatus: report.AIStatusPending}
		_, j, _ := q.Enqueue(ctx, jobs.EnqueueInput{Payload: map[string]string{"report_id": repID}, MaxAttempts: 3})

		az := NewAnalyzer(Config{APIKey: "valid-key", BaseURL: srv.URL, HTTPClient: srv.Client(), NowFunc: clk.Now})
		runner := analysis.NewRunner(q, st, st, az, nil, clk, logger, analysis.RunnerConfig{
			WorkerID:  "worker-429",
			Provider:  analysis.ProviderGemini,
			Model:     az.Model(),
			RetryBase: 10 * time.Second,
			RetryMax:  120 * time.Second,
		})

		// Attempt 1 -> 429 with Retry-After: 45s
		_, _ = runner.ProcessNext(ctx)
		gotJ, _ := q.GetByID(ctx, j.ID)
		if gotJ.Status != jobs.StatusQueued || !gotJ.RunAt.Equal(start.Add(45*time.Second)) {
			t.Fatalf("expected job QUEUED with RunAt = start+45s (%s), got status=%s RunAt=%s",
				start.Add(45*time.Second), gotJ.Status, gotJ.RunAt)
		}

		// At +20s (after normal 10s backoff, before 45s Retry-After), job must NOT run yet
		clk.Advance(20 * time.Second)
		if processed, _ := runner.ProcessNext(ctx); processed {
			t.Fatal("job ran before Retry-After 45s window elapsed")
		}

		// At +45s total, job runs attempt 2 and succeeds -> DISPATCHED P2
		clk.Advance(25 * time.Second)
		if processed, err := runner.ProcessNext(ctx); err != nil || !processed {
			t.Fatalf("expected attempt 2 to process, got processed=%v err=%v", processed, err)
		}
		if st.reports[repID].Status != report.StatusDispatched || *st.reports[repID].PriorityScore != 2 {
			t.Fatalf("expected DISPATCHED P2 after retry, got %+v", st.reports[repID])
		}
	})

	// 3. Photo read failure from shared storage -> retries bounded times -> NEEDS_REVIEW
	t.Run("missing_photo_in_shared_storage_retries_then_needs_review", func(t *testing.T) {
		localStor, err := storage.NewLocalStorage(t.TempDir())
		if err != nil {
			t.Fatalf("NewLocalStorage: %v", err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("Gemini API must not be called when photo read from storage fails")
		}))
		defer srv.Close()

		clk := &testClock{now: time.Date(2026, 12, 4, 11, 0, 0, 0, time.UTC)}
		q := &testQueue{clk: clk}
		st := newTestStore()
		repID := "30000000-0000-4000-8000-000000000020"
		st.reports[repID] = report.Report{
			ID:          repID,
			Description: "Atap koridor bocor.",
			Status:      report.StatusSubmitted,
			AIStatus:    report.AIStatusPending,
			Attachments: []attachment.Attachment{
				{ID: "att-missing", Kind: attachment.KindBefore, StorageKey: "before/missing-file.jpg", MimeType: attachment.MimeJPEG},
			},
		}
		_, _, _ = q.Enqueue(ctx, jobs.EnqueueInput{Payload: map[string]string{"report_id": repID}, MaxAttempts: 2})

		az := NewAnalyzer(Config{APIKey: "valid-key", BaseURL: srv.URL, HTTPClient: srv.Client()})
		runner := analysis.NewRunner(q, st, st, az, localStor, clk, logger, analysis.RunnerConfig{
			WorkerID:  "worker-photo-err",
			Provider:  analysis.ProviderGemini,
			RetryBase: 10 * time.Second,
			RetryMax:  60 * time.Second,
		})

		// Attempt 1 -> retryable PHOTO_READ
		_, _ = runner.ProcessNext(ctx)
		if st.reports[repID].Status == report.StatusNeedsReview {
			t.Fatal("should retry first photo read failure before NEEDS_REVIEW")
		}
		clk.Advance(15 * time.Second)

		// Attempt 2 (max_attempts=2) -> exhausted -> NEEDS_REVIEW
		_, _ = runner.ProcessNext(ctx)
		if st.reports[repID].Status != report.StatusNeedsReview {
			t.Fatalf("expected NEEDS_REVIEW after photo read retries exhausted, got %s", st.reports[repID].Status)
		}
	})

	t.Run("needs_review_true_routes_to_manual_admin_review_without_retry", func(t *testing.T) {
		clk := &testClock{now: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
		q := &testQueue{clk: clk}
		st := newTestStore()
		repID := "30000000-0000-4000-8000-000000000099"
		st.reports[repID] = report.Report{
			ID:          repID,
			Description: "Perangkat mati tapi foto gelap dan lokasi tidak disebut",
			Status:      report.StatusSubmitted,
			AIStatus:    report.AIStatusPending,
		}
		_, _, _ = q.Enqueue(ctx, jobs.EnqueueInput{
			Type:        jobs.TypeAIAnalysis,
			Payload:     map[string]string{"report_id": repID},
			DedupeKey:   "ai:" + repID,
			MaxAttempts: 3,
		})

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			outJSON := `{"damage_summary":"Pelapor melaporkan perangkat mati, namun foto terlalu gelap dan lokasi ruang tidak disebutkan.","location_category":"CLASSROOM","priority_score":3,"priority_reason":"Foto gelap dan informasi lokasi tidak cukup untuk memastikan kategori ruangan secara bertanggung jawab.","confidence_score":0.35,"needs_review":true}`
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(buildGeminiHTTPResponse(outJSON, "gemini-3.8-flash"))
		}))
		defer srv.Close()

		az := NewAnalyzer(Config{APIKey: "valid-key", BaseURL: srv.URL, HTTPClient: srv.Client()})
		runner := analysis.NewRunner(q, st, st, az, nil, clk, logger, analysis.RunnerConfig{
			WorkerID: "worker-needs-review",
			Provider: analysis.ProviderGemini,
		})

		processed, err := runner.ProcessNext(ctx)
		if err != nil || !processed {
			t.Fatalf("ProcessNext: processed=%v err=%v", processed, err)
		}
		rep := st.reports[repID]
		if rep.Status != report.StatusNeedsReview {
			t.Fatalf("expected report status NEEDS_REVIEW when AI sets needs_review=true, got %s", rep.Status)
		}
		if rep.PriorityScore != nil || rep.LocationCategory != nil {
			t.Fatalf("NEEDS_REVIEW report must keep category and priority NULL, got cat=%v prio=%v", rep.LocationCategory, rep.PriorityScore)
		}
	})
}

func TestGeminiPromptRulesAndConfidenceValidation(t *testing.T) {
	// Verify existing rules AND new visual/consistency/JSON rules are all present in SystemInstruction.
	requiredSnippets := []string{
		"ATURAN KEAMANAN & OBJEKTIVITAS",
		"ATURAN KATEGORI LOKASI",
		"ATURAN SKOR PRIORITAS",
		"Prioritas 5",
		"Prioritas 1",
		"### ATURAN ANALISIS VISUAL DAN KETIDAKPASTIAN",
		"### ATURAN KONSISTENSI KLASIFIKASI",
		"### ATURAN OUTPUT JSON",
		"confidence_score",
		"needs_review",
	}
	for _, snippet := range requiredSnippets {
		if !strings.Contains(SystemInstruction, snippet) {
			t.Errorf("SystemInstruction missing required section/snippet %q", snippet)
		}
	}

	// Verify out-of-range confidence_score is rejected as ErrInvalidAIOutput.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outJSON := `{"damage_summary":"Lampu koridor padam satu titik.","location_category":"PUBLIC_INFRASTRUCTURE","priority_score":3,"priority_reason":"Masih ada pencahayaan alternatif di koridor.","confidence_score":1.5,"needs_review":false}`
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(buildGeminiHTTPResponse(outJSON, "gemini-3.8-flash"))
	}))
	defer srv.Close()

	az := NewAnalyzer(Config{APIKey: "valid-key", BaseURL: srv.URL, HTTPClient: srv.Client()})
	_, err := az.Analyze(context.Background(), analysis.Input{
		ReportID:     "30000000-0000-4000-8000-000000000098",
		Description:  "Satu lampu koridor gedung A lantai 2 padam.",
		LocationNote: "Koridor Gedung A Lt 2",
	})
	if !errors.Is(err, analysis.ErrInvalidAIOutput) {
		t.Fatalf("expected ErrInvalidAIOutput for confidence_score=1.5, got %v", err)
	}
}

// TestGeminiAnalyzerLiveIntegration runs ONLY when RUN_GEMINI_LIVE_TEST=1 and GEMINI_API_KEY is set.
// Normal unit/CI runs (`go test ./...`) skip this automatically so tests stay fast and offline.
func TestGeminiAnalyzerLiveIntegration(t *testing.T) {
	if os.Getenv("RUN_GEMINI_LIVE_TEST") != "1" {
		t.Skip("skipping live Gemini API test (set RUN_GEMINI_LIVE_TEST=1 to execute)")
	}
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		t.Skip("skipping live Gemini API test: GEMINI_API_KEY is empty")
	}
	model := strings.TrimSpace(os.Getenv("GEMINI_MODEL"))
	if model == "" {
		model = analysis.DefaultGeminiModel
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	az := NewAnalyzer(Config{
		APIKey: apiKey,
		Model:  model,
	})
	res, err := az.Analyze(ctx, analysis.Input{
		ReportID:     "40000000-0000-4000-8000-000000000001",
		Description:  "AC ruang kuliah KU3.02.04 mati total sejak pagi sehingga ruangan sangat panas saat ujian.",
		LocationNote: "Gedung Kuliah Umum KU3 Ruang 02.04",
		Photos: []analysis.PhotoInput{
			{MimeType: attachment.MimeJPEG, Data: makeTinyJPEG(t)},
		},
	})
	if err != nil {
		t.Fatalf("live Gemini Analyze failed (model=%s): %v", model, err)
	}
	if res.LocationCategory != report.CategoryClassroom && res.LocationCategory != report.CategoryPublicInfrastructure {
		t.Fatalf("unexpected category: %q", res.LocationCategory)
	}
	if res.PriorityScore < 1 || res.PriorityScore > 5 {
		t.Fatalf("unexpected priority_score: %d", res.PriorityScore)
	}
	t.Logf("live Gemini test succeeded: model=%s category=%s priority=%d summary=%q",
		res.Model, res.LocationCategory, res.PriorityScore, res.DamageSummary)
}
