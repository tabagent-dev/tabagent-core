package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	langNavStart = "<!-- lang-nav:start -->"
	langNavEnd   = "<!-- lang-nav:end -->"
)

var rootReadmeNames = []string{
	"README.md",
	"README.zh-CN.md",
	"README.zh-TW.md",
	"README.ko.md",
	"README.ja.md",
	"README.fr.md",
	"README.de.md",
	"README.ru.md",
}

var nonEnglishReadmes = map[string]bool{
	"README.zh-CN.md": true,
	"README.zh-TW.md": true,
	"README.ko.md":    true,
	"README.ja.md":    true,
	"README.fr.md":    true,
	"README.de.md":    true,
	"README.ru.md":    true,
}

var rootReadmeSet = func() map[string]bool {
	set := make(map[string]bool, len(rootReadmeNames))
	for _, name := range rootReadmeNames {
		set[name] = true
	}
	return set
}()

var langNavLinkRE = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)

// Finding is one hygiene rule violation.
type Finding struct {
	File    string
	Line    int
	Rule    string
	Message string
}

func (f Finding) String() string {
	if f.Line > 0 {
		return fmt.Sprintf("%s:%d: %s: %s", f.File, f.Line, f.Rule, f.Message)
	}
	return fmt.Sprintf("%s: %s: %s", f.File, f.Rule, f.Message)
}

func lineAtOffset(content string, offset int) int {
	if offset < 0 {
		return 1
	}
	if offset > len(content) {
		offset = len(content)
	}
	return strings.Count(content[:offset], "\n") + 1
}

func appendPatternFindings(out []Finding, file, content string) []Finding {
	for _, pattern := range forbiddenPatterns {
		matches := pattern.re.FindAllStringIndex(content, -1)
		for _, match := range matches {
			out = append(out, Finding{
				File:    file,
				Line:    lineAtOffset(content, match[0]),
				Rule:    pattern.rule,
				Message: pattern.message,
			})
		}
	}
	return out
}

func appendBrandFindings(out []Finding, file, content string, allowListItem bool) []Finding {
	domainCount := strings.Count(content, brandDomain)
	if domainCount > 0 {
		if !allowListItem {
			out = append(out, Finding{
				File:    file,
				Line:    lineAtOffset(content, strings.Index(content, brandDomain)),
				Rule:    "brand-domain",
				Message: "brand domain reference is only allowed in the eight root README files",
			})
		} else {
			urlCount := strings.Count(content, canonicalBrandURL)
			if domainCount > 1 || urlCount > 1 {
				out = append(out, Finding{
					File:    file,
					Line:    lineAtOffset(content, strings.Index(content, brandDomain)),
					Rule:    "brand-domain",
					Message: "canonical brand URL may appear at most once",
				})
			}
			if urlCount != domainCount {
				out = append(out, Finding{
					File:    file,
					Line:    lineAtOffset(content, strings.Index(content, brandDomain)),
					Rule:    "brand-domain",
					Message: "brand domain must only appear as the canonical HTTPS URL",
				})
			}
		}
	}
	if !allowListItem {
		if idx := strings.Index(content, brandName); idx >= 0 {
			out = append(out, Finding{
				File:    file,
				Line:    lineAtOffset(content, idx),
				Rule:    "brand-name",
				Message: "brand term is only allowed in the eight root README files",
			})
		}
	}
	return out
}

var allowedRuneRanges = [][2]rune{
	{0x00A0, 0x024F},
	{0x02B0, 0x036F},
	{0x1E00, 0x1EFF},
	{0x2000, 0x206F},
	{0x20A0, 0x20CF},
	{0x2100, 0x214F},
	{0x2150, 0x218F},
	{0x2190, 0x21FF},
	{0x2200, 0x22FF},
	{0x2300, 0x23FF},
	{0x2460, 0x24FF},
	{0x2500, 0x257F},
	{0x2580, 0x259F},
	{0x25A0, 0x25FF},
	{0x2600, 0x27BF},
	{0xFE00, 0xFE0F},
}

func isAllowedRune(r rune) bool {
	if r <= 0x7F || r == 0xFEFF {
		return true
	}
	for _, bounds := range allowedRuneRanges {
		if r >= bounds[0] && r <= bounds[1] {
			return true
		}
	}
	return false
}

func isUTF8Fixture(relPath string) bool {
	return strings.HasSuffix(path.Base(filepath.ToSlash(relPath)), "_utf8_fixture_test.go")
}

func maskLangNav(content string) string {
	start := strings.Index(content, langNavStart)
	if start < 0 {
		return content
	}
	endRel := strings.Index(content[start:], langNavEnd)
	if endRel < 0 {
		return content
	}
	end := start + endRel + len(langNavEnd)
	masked := []byte(content)
	for i := start; i < end; i++ {
		if masked[i] != '\n' {
			masked[i] = ' '
		}
	}
	return string(masked)
}

func firstDisallowedRune(content string) (int, rune, bool) {
	line := 1
	for _, r := range content {
		if r == '\n' {
			line++
			continue
		}
		if !isAllowedRune(r) {
			return line, r, true
		}
	}
	return 0, 0, false
}

func appendScriptFindings(out []Finding, file, content string) []Finding {
	if line, r, found := firstDisallowedRune(content); found {
		out = append(out, Finding{
			File:    file,
			Line:    line,
			Rule:    "english-only",
			Message: fmt.Sprintf("non-English script character U+%04X is not allowed", r),
		})
	}
	return out
}

func checkFile(relPath, content string) []Finding {
	relPath = filepath.ToSlash(relPath)
	base := path.Base(relPath)
	isRoot := !strings.Contains(relPath, "/")
	isAllowedReadme := isRoot && rootReadmeSet[relPath]

	var findings []Finding
	findings = appendPatternFindings(findings, relPath, content)
	findings = appendBrandFindings(findings, relPath, content, isAllowedReadme)

	if isRoot && nonEnglishReadmes[relPath] {
		return findings
	}
	if isUTF8Fixture(relPath) {
		return findings
	}
	scriptContent := content
	if isRoot && base == "README.md" {
		scriptContent = maskLangNav(content)
	}
	if strings.ContainsRune(scriptContent, 0) {
		return findings
	}
	return appendScriptFindings(findings, relPath, scriptContent)
}

func listRepositoryFiles(root string) ([]string, error) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z", "-co", "--exclude-standard")
	output, err := cmd.Output()
	if err == nil {
		parts := strings.Split(string(output), "\x00")
		files := make([]string, 0, len(parts))
		for _, part := range parts {
			if part == "" {
				continue
			}
			files = append(files, filepath.ToSlash(part))
		}
		sort.Strings(files)
		return files, nil
	}
	var files []string
	walkErr := filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() || entry.Type()&fs.ModeSymlink != 0 {
			rel, relErr := filepath.Rel(root, current)
			if relErr != nil {
				return relErr
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	sort.Strings(files)
	return files, nil
}

// ScanRepository checks all repository files plus the 8-README sync contract.
func ScanRepository(root string) ([]Finding, error) {
	files, err := listRepositoryFiles(root)
	if err != nil {
		return nil, err
	}
	var findings []Finding
	for _, relPath := range files {
		fullPath := filepath.Join(root, filepath.FromSlash(relPath))
		data, readErr := os.ReadFile(fullPath)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("read %s: %w", relPath, readErr)
		}
		findings = append(findings, checkFile(relPath, string(data))...)
	}
	findings = append(findings, checkReadmes(root)...)
	return findings, nil
}

func extractLangNav(content string) (string, bool) {
	start := strings.Index(content, langNavStart)
	if start < 0 {
		return "", false
	}
	searchFrom := start + len(langNavStart)
	endRel := strings.Index(content[searchFrom:], langNavEnd)
	if endRel < 0 {
		return "", false
	}
	return content[searchFrom : searchFrom+endRel], true
}

func checkLangNav(file, content string) []Finding {
	var findings []Finding
	block, ok := extractLangNav(content)
	if !ok {
		return append(findings, Finding{
			File:    file,
			Rule:    "readme-sync",
			Message: "missing language navigation markers",
		})
	}
	expected := make(map[string]bool, len(rootReadmeNames)-1)
	for _, name := range rootReadmeNames {
		if name != file {
			expected[name] = true
		}
	}
	links := langNavLinkRE.FindAllStringSubmatch(block, -1)
	seen := make(map[string]bool, len(links))
	for _, match := range links {
		target := strings.TrimSpace(match[1])
		if target == file {
			findings = append(findings, Finding{
				File:    file,
				Rule:    "readme-sync",
				Message: "language navigation links to itself",
			})
			continue
		}
		if !expected[target] {
			findings = append(findings, Finding{
				File:    file,
				Rule:    "readme-sync",
				Message: "language navigation has a broken or unexpected link",
			})
			continue
		}
		if seen[target] {
			findings = append(findings, Finding{
				File:    file,
				Rule:    "readme-sync",
				Message: "language navigation contains a duplicate link",
			})
			continue
		}
		seen[target] = true
	}
	if len(seen) != len(expected) {
		findings = append(findings, Finding{
			File:    file,
			Rule:    "readme-sync",
			Message: fmt.Sprintf("language navigation links to %d files, want %d", len(seen), len(expected)),
		})
	}
	return findings
}

func countTopLevelSections(content string) int {
	count := 0
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "## ") {
			count++
		}
	}
	return count
}

func checkReadmes(root string) []Finding {
	var findings []Finding
	contents := make(map[string]string, len(rootReadmeNames))
	for _, name := range rootReadmeNames {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			findings = append(findings, Finding{
				File:    name,
				Rule:    "readme-sync",
				Message: "missing required localized README file",
			})
			continue
		}
		content := string(data)
		contents[name] = content
		findings = append(findings, checkLangNav(name, content)...)
	}
	baseName := ""
	baseCount := 0
	for _, name := range rootReadmeNames {
		content, ok := contents[name]
		if !ok {
			continue
		}
		count := countTopLevelSections(content)
		if baseName == "" {
			baseName = name
			baseCount = count
			continue
		}
		if count != baseCount {
			findings = append(findings, Finding{
				File: name,
				Rule: "readme-sync",
				Message: fmt.Sprintf("top-level section count %d does not match %s (%d)",
					count, baseName, baseCount),
			})
		}
	}
	return findings
}
