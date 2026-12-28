package main

import (
	"fmt"
	"os/exec"
	"strings"
)

// CommitMessage represents one commit subject/body pair for hygiene checks.
type CommitMessage struct {
	Hash    string
	Message string
}

// CheckCommitMessages validates commit messages for hygiene and English-only
// content.
func CheckCommitMessages(messages []CommitMessage) []Finding {
	var findings []Finding
	for _, commit := range messages {
		file := "commit " + commit.Hash
		findings = appendPatternFindings(findings, file, commit.Message)
		findings = appendBrandFindings(findings, file, commit.Message, false)
		findings = appendScriptFindings(findings, file, commit.Message)
	}
	return findings
}

func parseGitLog(output string) []CommitMessage {
	var messages []CommitMessage
	for _, record := range strings.Split(output, "\x1e") {
		record = strings.TrimLeft(record, "\n")
		if record == "" {
			continue
		}
		hash, message, ok := strings.Cut(record, "\x1f")
		if !ok {
			continue
		}
		messages = append(messages, CommitMessage{
			Hash:    strings.TrimSpace(hash),
			Message: strings.TrimRight(message, "\n"),
		})
	}
	return messages
}

// CheckCommitsSince checks commit messages in baseRef..HEAD.
func CheckCommitsSince(root, baseRef string) ([]Finding, error) {
	if baseRef == "" || strings.HasPrefix(baseRef, "-") {
		return nil, fmt.Errorf("invalid base ref %q", baseRef)
	}
	cmd := exec.Command("git", "-C", root, "log", "--format=%H%x1f%B%x1e", baseRef+"..HEAD")
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git log %s..HEAD: %w", baseRef, err)
	}
	return CheckCommitMessages(parseGitLog(string(output))), nil
}
