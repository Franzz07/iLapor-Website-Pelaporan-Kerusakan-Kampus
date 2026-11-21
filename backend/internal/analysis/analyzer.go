package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"ilapor/backend/internal/report"
)

const (
	// ProviderMock identifies the deterministic local MockAnalyzer used in Phase 2–3.
	ProviderMock = "mock"

	// DefaultPromptVersion is recorded in ai_analyses.prompt_version.
	DefaultPromptVersion = "v1.0-phase2-mock"
)

// Error codes persisted in ai_analyses.error_code (schema-design.md §3).
const (
	ErrCodeTimeout       = "TIMEOUT"
	ErrCodeRateLimit     = "RATE_LIMIT"
	ErrCodeInvalidOutput = "INVALID_OUTPUT"
	ErrCodeNetwork       = "NETWORK"
	ErrCodeWorkerTimeout = "WORKER_TIMEOUT"
)

var (
	// ErrInvalidAIOutput indicates the analyzer returned output that violates the domain schema.
	ErrInvalidAIOutput = errors.New("invalid AI analyzer output")
)

// PhotoInput holds metadata and optional binary bytes of a BEFORE photo passed to an Analyzer.
// Reporter personal information (name, email, user_id) is never included in Input (system-design.md §8).
type PhotoInput struct {
	MimeType string
	Data     []byte
}

// Input represents the privacy-safe report payload sent to an AI Analyzer.
type Input struct {
	ReportID     string
	Description  string
	LocationNote string
	Photos       []PhotoInput
}

// Result represents the structured classification output returned by an Analyzer.
type Result struct {
	Provider         string          `json:"provider,omitempty"`
	Model            string          `json:"model,omitempty"`
	PromptVersion    string          `json:"prompt_version,omitempty"`
	DamageSummary    string          `json:"damage_summary"`
	LocationCategory string          `json:"location_category"`
	PriorityScore    int             `json:"priority_score"`
	PriorityReason   string          `json:"priority_reason"`
	RawResponse      json.RawMessage `json:"raw_response,omitempty"`
}

// Analyzer defines the small consumer interface for AI report classification (backend-design.md §9).
// Implementations: MockAnalyzer (Phase 2–3), Gemini Analyzer (Phase 4).
type Analyzer interface {
	Analyze(ctx context.Context, in Input) (Result, error)
}

// ValidateResult strictly validates an Analyzer output before it can be applied to a report.
// It never assigns a default priority 3 if the score or category is missing or out of bounds.
func ValidateResult(res Result) (Result, error) {
	cat := strings.TrimSpace(res.LocationCategory)
	if !report.IsValidCategory(cat) {
		return Result{}, fmt.Errorf("%w: location_category %q must be CLASSROOM or PUBLIC_INFRASTRUCTURE", ErrInvalidAIOutput, cat)
	}
	if !report.IsValidPriority(res.PriorityScore) {
		return Result{}, fmt.Errorf("%w: priority_score %d must be between 1 and 5", ErrInvalidAIOutput, res.PriorityScore)
	}
	summary := strings.TrimSpace(res.DamageSummary)
	if len(summary) < 5 || len(summary) > 1000 {
		return Result{}, fmt.Errorf("%w: damage_summary must be 5..1000 characters", ErrInvalidAIOutput)
	}
	reason := strings.TrimSpace(res.PriorityReason)
	if len(reason) < 5 || len(reason) > 1000 {
		return Result{}, fmt.Errorf("%w: priority_reason must be 5..1000 characters", ErrInvalidAIOutput)
	}

	res.LocationCategory = cat
	res.DamageSummary = summary
	res.PriorityReason = reason
	if strings.TrimSpace(res.Provider) == "" {
		res.Provider = ProviderMock
	}
	if strings.TrimSpace(res.PromptVersion) == "" {
		res.PromptVersion = DefaultPromptVersion
	}
	if len(res.RawResponse) == 0 {
		raw, _ := json.Marshal(map[string]any{
			"damage_summary":    res.DamageSummary,
			"location_category": res.LocationCategory,
			"priority_score":    res.PriorityScore,
			"priority_reason":   res.PriorityReason,
		})
		res.RawResponse = raw
	}
	return res, nil
}

// MockAnalyzer provides a deterministic, local rule-based simulation of AI facility damage classification
// for Phase 2–3 development and testing without calling external Gemini APIs.
type MockAnalyzer struct {
	PromptVersion string
}

// NewMockAnalyzer constructs a deterministic MockAnalyzer.
func NewMockAnalyzer() *MockAnalyzer {
	return &MockAnalyzer{
		PromptVersion: DefaultPromptVersion,
	}
}

// Analyze inspects the report description and location note using deterministic keyword rules
// to produce a repeatable Result for testing and local demo runs.
func (m *MockAnalyzer) Analyze(ctx context.Context, in Input) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	combined := strings.ToLower(strings.TrimSpace(in.Description + " " + in.LocationNote))
	if combined == "" {
		return Result{}, fmt.Errorf("%w: empty description for analysis", ErrInvalidAIOutput)
	}

	category := classifyMockCategory(combined)
	priority, reason := classifyMockPriority(combined, category)
	summary := buildMockDamageSummary(in.Description, category, len(in.Photos))

	promptVer := strings.TrimSpace(m.PromptVersion)
	if promptVer == "" {
		promptVer = DefaultPromptVersion
	}

	raw, _ := json.Marshal(map[string]any{
		"simulated":         true,
		"provider":          ProviderMock,
		"damage_summary":    summary,
		"location_category": category,
		"priority_score":    priority,
		"priority_reason":   reason,
		"photo_count":       len(in.Photos),
	})

	return Result{
		Provider:         ProviderMock,
		Model:            "mock-deterministic-v1",
		PromptVersion:    promptVer,
		DamageSummary:    summary,
		LocationCategory: category,
		PriorityScore:    priority,
		PriorityReason:   reason,
		RawResponse:      raw,
	}, nil
}

func classifyMockCategory(text string) string {
	infraKeywords := []string{
		"jalan", "aspal", "trotoar", "toilet", "wc", "kamar mandi",
		"lift", "elevator", "koridor", "lorong", "parkir", "taman",
		"gerbang", "atap gedung", "pipa utama", "lampu jalan", "tangga darurat",
	}
	classroomKeywords := []string{
		"kelas", "ruang kuliah", "proyektor", "projector", "whiteboard",
		"papan tulis", "ac ", "ac-", "pendingin", "audio", "speaker", "mic",
		"mikrofon", "kursi kuliah", "meja dosen", "hdmi", "vga", "layar presentasi",
	}

	infraScore := 0
	for _, kw := range infraKeywords {
		if strings.Contains(text, kw) {
			infraScore++
		}
	}
	classScore := 0
	for _, kw := range classroomKeywords {
		if strings.Contains(text, kw) {
			classScore++
		}
	}

	if infraScore > classScore {
		return report.CategoryPublicInfrastructure
	}
	return report.CategoryClassroom
}

func classifyMockPriority(text string, category string) (int, string) {
	switch {
	case containsAny(text, "kebakaran", "api", "asap", "korsleting", "kabel terkelupas", "terjebak di lift", "banjir", "ambruk", "darurat", "berbahaya"):
		return 5, "Kondisi darurat atau membahayakan keselamatan pengguna fasilitas kampus dan membutuhkan respons segera."
	case containsAny(text, "mati total", "tidak menyala", "bocor deras", "pecah", "berlubang dalam", "rusak parah", "perkuliahan terhenti"):
		return 4, "Kerusakan berdampak langsung pada kelangsungan kegiatan akademik atau akses utama fasilitas kampus."
	case containsAny(text, "berkedip", "redup", "kurang dingin", "berisik", "macet", "kotor", "mampet"):
		return 3, "Kerusakan mengganggu kenyamanan penggunaan fasilitas namun masih dapat ditangani dalam jadwal pemeliharaan menengah."
	case containsAny(text, "cat mengelupas", "goresan", "engsel longgar", "stiker"):
		return 1, "Kerusakan bersifat kosmetik ringan dan tidak menghambat fungsi utama fasilitas."
	default:
		if category == report.CategoryPublicInfrastructure {
			return 3, "Gangguan fasilitas umum kampus dengan tingkat urgensi menengah."
		}
		return 3, "Gangguan perangkat ruang kelas dengan tingkat urgensi menengah."
	}
}

func buildMockDamageSummary(description string, category string, photoCount int) string {
	trimmed := strings.TrimSpace(description)
	if len(trimmed) > 160 {
		trimmed = trimmed[:160] + "..."
	}
	catLabel := "fasilitas ruang kelas"
	if category == report.CategoryPublicInfrastructure {
		catLabel = "fasilitas infrastruktur umum"
	}
	return fmt.Sprintf("Laporan kerusakan %s (%d foto lampiran): %s", catLabel, photoCount, trimmed)
}

func containsAny(text string, keywords ...string) bool {
	for _, kw := range keywords {
		if strings.Contains(text, kw) {
			return true
		}
	}
	return false
}
