package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sampleText(codes ...rune) string {
	var b strings.Builder
	for _, code := range codes {
		b.WriteRune(code)
	}
	return b.String()
}

func hasRule(findings []Finding, rule string) bool {
	for _, finding := range findings {
		if finding.Rule == rule {
			return true
		}
	}
	return false
}

func TestForbiddenPatternsTable(t *testing.T) {
	cases := []struct {
		name    string
		content string
		rule    string
	}{
		{"private domain cn", "visit " + "tab" + "agent" + ".com" + ".cn" + " now", "private-domain"},
		{"private network url", "http://" + "service" + "." + "internal" + "/api", "private-domain"},
		{"unix host path", "file at " + "/" + "Users/" + "alice/repo", "local-host-path"},
		{"linux host path", "file at " + "/" + "home/" + "bob/repo", "local-host-path"},
		{"windows host path", "file at C:" + "\\" + "Users" + "\\" + "carol\\repo", "local-host-path"},
		{"internal id ps", "ref " + "PS" + "-" + "123", "internal-id"},
		{"internal id auth", "ref " + "AUTH" + "-" + "42", "internal-id"},
		{"internal id tc", "ref " + "TC" + "-" + "7", "internal-id"},
		{"internal id watch", "ref " + "WATCH" + "-" + "9", "internal-id"},
		{"internal id issue", "ref " + "ISSUE" + "-" + "100", "internal-id"},
		{"commercial brand", "uses " + "tab" + "agent" + "-pro" + " today", "commercial-term"},
		{"commercial offering", "the " + "enterprise" + " " + "edition" + " build", "commercial-term"},
		{"private ref", "value " + "private" + "-" + "sync" + " marker", "sync-reference"},
		{"origin ref", "value " + "sync" + "-" + "origin" + " marker", "sync-reference"},
		{"relay token", "node " + "07" + "c2" + " marker", "relay-token"},
		{"relay token underscore", "node_" + "07" + "c2" + "_relay", "relay-token"},
		{"relay token slash uppercase", "path/" + "07" + "C2" + "/end", "relay-token"},
		{"multi segment ps", "ref " + "PS" + "-" + "GEN" + "-" + "14", "internal-id"},
		{"multi segment watch", "ref " + "WATCH" + "-" + "PI" + "-" + "001", "internal-id"},
		{"multi segment tc", "ref " + "TC" + "-" + "C" + "-" + "01", "internal-id"},
		{"multi segment issue", "ref " + "ISSUE" + "-" + "20261203" + "-" + "002", "internal-id"},
		{"realtime transport term", "uses " + "web" + "rtc" + " transport", "private-leakage"},
		{"shared secret field", "field " + "turn" + "_" + "shared" + "_" + "secret" + " = 1", "private-leakage"},
		{"sync from brand", "docs " + "sync" + " from " + brandName + " export", "sync-reference"},
		{"sync from brand case insensitive", "docs " + "SYNC" + " FROM " + "tab" + "agent" + " export", "sync-reference"},
		{"openai key shape", "key " + "s" + "k-" + strings.Repeat("a", 24), "secret-prefix"},
		{"github token shape", "key " + "gh" + "p_" + strings.Repeat("a", 24), "secret-prefix"},
		{"github pat shape", "key " + "github" + "_" + "pat" + "_" + strings.Repeat("a", 24), "secret-prefix"},
		{"aws key shape", "key " + "AK" + "IA" + "ABCDEFGHIJKLMNOP", "secret-prefix"},
		{"slack token shape", "key " + "xo" + "x" + "b-" + "1234567890abc", "secret-prefix"},
		{"google key shape", "key " + "AI" + "za" + strings.Repeat("a", 24), "secret-prefix"},
		{"private key block", "-----BEGIN " + "RSA " + "PRIVATE KEY-----", "secret-prefix"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			findings := checkFile("docs/notes.txt", tc.content)
			if !hasRule(findings, tc.rule) {
				t.Fatalf("expected rule %q, got %v", tc.rule, findings)
			}
		})
	}
}

func TestInternalIDAndRelayTokenRequireDigitOrBoundary(t *testing.T) {
	if findings := checkFile("docs/notes.txt", "PS"+"-"+"GEN"+" and "+"WATCH"+"-"+"PI"+" are plain words"); hasRule(findings, "internal-id") {
		t.Fatalf("internal IDs without digits must not match: %v", findings)
	}
	if findings := checkFile("docs/notes.txt", "token "+"x"+"07"+"c2"+"y"+" embedded"); hasRule(findings, "relay-token") {
		t.Fatalf("relay token adjacent to letters must not match: %v", findings)
	}
}

func TestCleanFileHasNoFindings(t *testing.T) {
	content := "Clean ASCII content with tabagent-core module name.\n" +
		"Box drawing: " + sampleText(0x2500, 0x2502) + "\n" +
		"Punctuation: " + sampleText(0x2014, 0x2019, 0x2192) + "\n" +
		"Latin accents: " + sampleText(0x00E9, 0x00FC) + "\n"
	findings := checkFile("docs/clean.md", content)
	if len(findings) != 0 {
		t.Fatalf("expected no findings, got %v", findings)
	}
}

func TestEnglishOnlyScriptDetection(t *testing.T) {
	cases := []struct {
		name string
		rune rune
	}{
		{"cjk", 0x4F60},
		{"hiragana", 0x3042},
		{"katakana", 0x30A2},
		{"hangul", 0xAC00},
		{"cyrillic", 0x0416},
		{"arabic", 0x0627},
		{"greek", 0x03B1},
		{"devanagari", 0x0915},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			findings := checkFile("docs/script.txt", "prefix "+sampleText(tc.rune)+" suffix")
			if !hasRule(findings, "english-only") {
				t.Fatalf("expected english-only finding, got %v", findings)
			}
		})
	}
}

func TestEnglishOnlyExemptions(t *testing.T) {
	sample := "prefix " + sampleText(0x4F60, 0x3042, 0xAC00, 0x0416)
	if findings := checkFile("README.zh-CN.md", sample); len(findings) != 0 {
		t.Fatalf("localized README should be exempt, got %v", findings)
	}
	if findings := checkFile("pkg/utf8_boundary_utf8_fixture_test.go", sample); len(findings) != 0 {
		t.Fatalf("UTF-8 fixture should be exempt, got %v", findings)
	}
	readmeWithNav := langNavStart + "\n" + sampleText(0x4F60) + "\n" + langNavEnd + "\n# Title\n"
	if findings := checkFile("README.md", readmeWithNav); len(findings) != 0 {
		t.Fatalf("README.md lang-nav block should be exempt, got %v", findings)
	}
	readmeOutsideNav := readmeWithNav + sampleText(0x4F60)
	if !hasRule(checkFile("README.md", readmeOutsideNav), "english-only") {
		t.Fatal("expected non-English text outside lang-nav block to be rejected")
	}
}

func TestBrandAndDomainAssociation(t *testing.T) {
	allowed := "# Title\n\n" + brandName + " " + canonicalBrandURL + "\n"
	if findings := checkFile("README.md", allowed); len(findings) != 0 {
		t.Fatalf("allowed README content should pass, got %v", findings)
	}
	twice := allowed + "again " + canonicalBrandURL + "\n"
	if !hasRule(checkFile("README.md", twice), "brand-domain") {
		t.Fatal("duplicate canonical URL must be rejected")
	}
	nonCanonical := "domain " + brandDomain + "\n"
	if !hasRule(checkFile("README.md", nonCanonical), "brand-domain") {
		t.Fatal("non-canonical domain reference must be rejected")
	}
	outside := "mentions " + brandName + " and " + canonicalBrandURL + "\n"
	findings := checkFile("docs/guide.md", outside)
	if !hasRule(findings, "brand-name") || !hasRule(findings, "brand-domain") {
		t.Fatalf("expected brand-name and brand-domain findings, got %v", findings)
	}
	nonRootReadme := "mentions " + brandName + "\n"
	if !hasRule(checkFile("docs/README.md", nonRootReadme), "brand-name") {
		t.Fatal("nested README is not one of the eight allowed root READMEs")
	}
}

func buildReadme(name string, linkOverride func([]string)) string {
	var nav []string
	for _, other := range rootReadmeNames {
		if other == name {
			nav = append(nav, "**"+name+"**")
			continue
		}
		nav = append(nav, "["+other+"]("+other+")")
	}
	if linkOverride != nil {
		linkOverride(nav)
	}
	return langNavStart + "\n" + strings.Join(nav, " | ") + "\n" + langNavEnd +
		"\n\n# Title\n\n## One\n\n## Two\n"
}

func writeValidReadmeSet(t *testing.T, dir string) {
	t.Helper()
	for _, name := range rootReadmeNames {
		content := buildReadme(name, nil)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
}

func TestReadmeSyncValid(t *testing.T) {
	dir := t.TempDir()
	writeValidReadmeSet(t, dir)
	if findings := checkReadmes(dir); len(findings) != 0 {
		t.Fatalf("expected valid README sync, got %v", findings)
	}
}

func TestReadmeSyncMissingFile(t *testing.T) {
	dir := t.TempDir()
	writeValidReadmeSet(t, dir)
	if err := os.Remove(filepath.Join(dir, "README.ko.md")); err != nil {
		t.Fatal(err)
	}
	if !hasRule(checkReadmes(dir), "readme-sync") {
		t.Fatal("expected missing README finding")
	}
}

func TestReadmeSyncBrokenLink(t *testing.T) {
	dir := t.TempDir()
	writeValidReadmeSet(t, dir)
	content := buildReadme("README.md", func(nav []string) {
		for i, item := range nav {
			if strings.Contains(item, "README.fr.md") {
				nav[i] = "[Français](README.missing.md)"
			}
		}
	})
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if !hasRule(checkReadmes(dir), "readme-sync") {
		t.Fatal("expected broken lang-nav link finding")
	}
}

func TestReadmeSyncDuplicateAndSelfLink(t *testing.T) {
	if !hasRule(checkLangNav("README.md", buildReadme("README.md", func(nav []string) {
		for i, item := range nav {
			if strings.Contains(item, "README.de.md") {
				nav[i] = "[Deutsch](README.fr.md)"
			}
		}
	})), "readme-sync") {
		t.Fatal("expected duplicate/missing link finding")
	}
	if !hasRule(checkLangNav("README.md", buildReadme("README.md", func(nav []string) {
		nav[0] = "[English](README.md)"
	})), "readme-sync") {
		t.Fatal("expected self-link finding")
	}
}

func TestReadmeSyncSectionCountMismatch(t *testing.T) {
	dir := t.TempDir()
	writeValidReadmeSet(t, dir)
	path := filepath.Join(dir, "README.ja.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, []byte("\n## Extra\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if !hasRule(checkReadmes(dir), "readme-sync") {
		t.Fatal("expected section count mismatch finding")
	}
}

func TestScanRepositoryDetectsViolations(t *testing.T) {
	dir := t.TempDir()
	writeValidReadmeSet(t, dir)
	cleanPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(cleanPath, []byte("clean module tabagent-core\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	findings, err := ScanRepository(dir)
	if err != nil {
		t.Fatalf("scan clean repository: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected clean repository, got %v", findings)
	}
	badPath := filepath.Join(dir, "bad.txt")
	badContent := "ref " + "PS" + "-" + "123" + " at " + "/" + "Users/" + "alice/x\n"
	if err := os.WriteFile(badPath, []byte(badContent), 0o600); err != nil {
		t.Fatal(err)
	}
	findings, err = ScanRepository(dir)
	if err != nil {
		t.Fatalf("scan bad repository: %v", err)
	}
	if !hasRule(findings, "internal-id") || !hasRule(findings, "local-host-path") {
		t.Fatalf("expected internal-id and local-host-path findings, got %v", findings)
	}
}

func TestRunCLICleanAndFailing(t *testing.T) {
	dir := t.TempDir()
	writeValidReadmeSet(t, dir)
	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"-root", dir}, &stdout, &stderr); code != 0 {
		t.Fatalf("expected clean CLI exit, code=%d stderr=%s", code, stderr.String())
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.txt"),
		[]byte("mentions "+brandName+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runCLI([]string{"-root", dir}, &stdout, &stderr); code != 1 {
		t.Fatalf("expected failing CLI exit, code=%d stdout=%s", code, stdout.String())
	}
	if !strings.Contains(stderr.String(), "brand-name") {
		t.Fatalf("expected brand-name diagnostic, got %q", stderr.String())
	}
}
