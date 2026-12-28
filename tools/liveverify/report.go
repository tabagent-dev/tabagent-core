package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	statusPassed  = "passed"
	statusFailed  = "failed"
	statusSkipped = "skipped"
)

// StepResult is one verification step outcome.
type StepResult struct {
	Name       string         `json:"name"`
	Status     string         `json:"status"`
	DurationMS int64          `json:"duration_ms"`
	Details    map[string]any `json:"details,omitempty"`
	Error      string         `json:"error,omitempty"`
}

// Report is the sanitized live verification report.
type Report struct {
	Driver               string       `json:"driver"`
	Model                string       `json:"model,omitempty"`
	Effort               string       `json:"effort,omitempty"`
	Status               string       `json:"status"`
	StartedAt            time.Time    `json:"started_at"`
	CompletedAt          time.Time    `json:"completed_at"`
	Version              string       `json:"version,omitempty"`
	Features             []string     `json:"features,omitempty"`
	RuntimePrerequisites []string     `json:"runtime_prerequisites,omitempty"`
	Models               []string     `json:"models,omitempty"`
	Steps                []StepResult `json:"steps"`
}

var (
	bearerTokenRE = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/-]+=*`)
	secretPairRE  = regexp.MustCompile(`(?i)((?:api[_-]?key|token|secret|password|credential)\s*[=:]\s*)\S+`)
	prefixKeyRE   = regexp.MustCompile(`\b(?:sk|pk|rk|xox[baprs])[-_][A-Za-z0-9_-]{8,}`)
	homePathRE    = regexp.MustCompile(`(?:/(?:Users|home)/[^/\s]+|[A-Za-z]:\\Users\\[^\\\s]+)`)
)

func sanitizeText(text string) string {
	if text == "" {
		return ""
	}
	sanitized := bearerTokenRE.ReplaceAllString(text, "${1}[redacted]")
	sanitized = secretPairRE.ReplaceAllString(sanitized, "${1}[redacted]")
	sanitized = prefixKeyRE.ReplaceAllString(sanitized, "[redacted]")
	sanitized = homePathRE.ReplaceAllString(sanitized, "[home]")
	sanitized = strings.ReplaceAll(sanitized, "\n", " ")
	sanitized = strings.ReplaceAll(sanitized, "\r", " ")
	if len(sanitized) > 600 {
		sanitized = sanitized[:600] + "..."
	}
	return sanitized
}

func newReport(opts Options) Report {
	return Report{
		Driver:    opts.Driver,
		Model:     opts.Model,
		Effort:    opts.Effort,
		Status:    statusPassed,
		StartedAt: time.Now().UTC(),
		Steps:     []StepResult{},
	}
}

func (r *Report) addStep(result StepResult) {
	if result.Error != "" {
		result.Error = sanitizeText(result.Error)
	}
	r.Steps = append(r.Steps, result)
}

// Finalize sets the overall report status and completion timestamp.
func (r *Report) Finalize() {
	r.CompletedAt = time.Now().UTC()
	r.Status = statusPassed
	for _, step := range r.Steps {
		if step.Status == statusFailed {
			r.Status = statusFailed
			return
		}
	}
}

// JSON encodes the report as indented JSON.
func (r Report) JSON() ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}

func markdownCell(value string) string {
	value = strings.ReplaceAll(value, "|", "\\|")
	value = strings.ReplaceAll(value, "\n", " ")
	return sanitizeText(value)
}

func formatDetails(details map[string]any) string {
	if len(details) == 0 {
		return "-"
	}
	keys := make([]string, 0, len(details))
	for key := range details {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		encoded, err := json.Marshal(details[key])
		value := ""
		if err == nil {
			value = string(encoded)
		}
		parts = append(parts, key+"="+markdownCell(value))
	}
	return strings.Join(parts, "; ")
}

// Markdown renders a sanitized human-readable summary.
func (r Report) Markdown() string {
	var b strings.Builder
	b.WriteString("# Live Verification Report\n\n")
	b.WriteString("- Driver: " + markdownCell(r.Driver) + "\n")
	if r.Model != "" {
		b.WriteString("- Model: " + markdownCell(r.Model) + "\n")
	}
	if r.Effort != "" {
		b.WriteString("- Effort: " + markdownCell(r.Effort) + "\n")
	}
	b.WriteString("- Status: " + r.Status + "\n")
	if r.Version != "" {
		b.WriteString("- Version: " + markdownCell(r.Version) + "\n")
	}
	if len(r.RuntimePrerequisites) > 0 {
		b.WriteString("- Runtime prerequisites: " + markdownCell(strings.Join(r.RuntimePrerequisites, ", ")) + "\n")
	}
	if len(r.Features) > 0 {
		b.WriteString("- Features: " + markdownCell(strings.Join(r.Features, ", ")) + "\n")
	}
	if len(r.Models) > 0 {
		b.WriteString("- Model count: " + itoa(len(r.Models)) + "\n")
	}
	b.WriteString("\n| Step | Status | Duration | Details |\n")
	b.WriteString("| --- | --- | --- | --- |\n")
	for _, step := range r.Steps {
		details := formatDetails(step.Details)
		if step.Error != "" {
			if details == "-" {
				details = "error=" + markdownCell(step.Error)
			} else {
				details += "; error=" + markdownCell(step.Error)
			}
		}
		b.WriteString("| " + step.Name + " | " + step.Status + " | " + itoa(int(step.DurationMS)) + "ms | " + details + " |\n")
	}
	return b.String()
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 12)
	for value > 0 {
		digits = append(digits, byte('0'+value%10))
		value /= 10
	}
	for left, right := 0, len(digits)-1; left < right; left, right = left+1, right-1 {
		digits[left], digits[right] = digits[right], digits[left]
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

func markdownPath(reportPath string) string {
	if strings.HasSuffix(reportPath, ".json") {
		return strings.TrimSuffix(reportPath, ".json") + ".md"
	}
	return reportPath + ".md"
}

func writeReportFiles(report Report, reportPath string) error {
	jsonData, err := report.JSON()
	if err != nil {
		return err
	}
	if dir := filepath.Dir(reportPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(reportPath, jsonData, 0o600); err != nil {
		return err
	}
	return os.WriteFile(markdownPath(reportPath), []byte(report.Markdown()), 0o600)
}
