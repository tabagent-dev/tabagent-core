package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckCommitMessagesCleanAndForbidden(t *testing.T) {
	clean := []CommitMessage{
		{Hash: "abc123", Message: "feat(core): add streaming contracts\n\nDocument tabagent-core events."},
	}
	if findings := CheckCommitMessages(clean); len(findings) != 0 {
		t.Fatalf("expected clean commit messages, got %v", findings)
	}

	bad := []CommitMessage{
		{
			Hash:    "def456",
			Message: "feat: touch " + brandName + " and " + canonicalBrandURL + " and " + "/" + "Users/" + "alice\n\n" + "ref " + "AUTH" + "-" + "9" + "\n" + sampleText(0x4F60),
		},
	}
	findings := CheckCommitMessages(bad)
	for _, rule := range []string{"brand-name", "brand-domain", "local-host-path", "internal-id", "english-only"} {
		if !hasRule(findings, rule) {
			t.Fatalf("expected rule %q in %v", rule, findings)
		}
	}
}

func TestParseGitLog(t *testing.T) {
	output := "aaa\x1ffirst subject\n\nfirst body\x1e\nbbb\x1fsecond subject\x1e\n"
	messages := parseGitLog(output)
	if len(messages) != 2 {
		t.Fatalf("expected 2 commits, got %d", len(messages))
	}
	if messages[0].Hash != "aaa" || !strings.Contains(messages[0].Message, "first body") {
		t.Fatalf("unexpected first commit: %+v", messages[0])
	}
	if messages[1].Hash != "bbb" || messages[1].Message != "second subject" {
		t.Fatalf("unexpected second commit: %+v", messages[1])
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, output)
	}
}

func TestCheckCommitsSinceIntegration(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "config", "user.email", "test@example.invalid")
	runGit(t, dir, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-q", "-m", "chore: initialize")
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-q", "-m", "feat: clean English message\n\nBody text.")
	findings, err := CheckCommitsSince(dir, "HEAD~1")
	if err != nil {
		t.Fatalf("check commits: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected clean commit range, got %v", findings)
	}
	badMessage := "feat: secret " + "gh" + "p_" + strings.Repeat("a", 24)
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("three\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-q", "-m", badMessage)
	findings, err = CheckCommitsSince(dir, "HEAD~1")
	if err != nil {
		t.Fatalf("check bad commit: %v", err)
	}
	if !hasRule(findings, "secret-prefix") {
		t.Fatalf("expected secret-prefix finding, got %v", findings)
	}
	if _, err := CheckCommitsSince(dir, "-bad"); err == nil {
		t.Fatal("expected invalid base ref error")
	}
}
