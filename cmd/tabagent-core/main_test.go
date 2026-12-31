package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/port"
)

func runCLIForTest(t *testing.T, args []string, stdin string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr, strings.NewReader(stdin))
	return code, stdout.String(), stderr.String()
}

func TestDriversTableRendering(t *testing.T) {
	code, stdout, stderr := runCLIForTest(t, []string{"drivers"}, "")
	if code != 0 {
		t.Fatalf("drivers exit code=%d stderr=%s", code, stderr)
	}
	if stderr != "" {
		t.Fatalf("unexpected stderr: %s", stderr)
	}
	for _, expected := range []string{
		"DRIVER", "TRANSPORT", "CAPABILITIES",
		"codex", "JSON-RPC (app-server)",
		"opencode", "HTTP REST + SSE (serve)",
		"grok", "ACP (stdio)",
		"cursor", "ACP (stdio)",
		"antigravity", "ACP + headless CLI",
		"pi", "NDJSON RPC (stdio)",
		"claude", "Node.js SDK bridge",
		"qwen", "kimi", "minimax", "goose", "mimo",
		"streaming", "session_catalog", "history", "models",
		"usage_quota", "questions", "approvals",
	} {
		if !strings.Contains(stdout, expected) {
			t.Errorf("drivers output missing %q:\n%s", expected, stdout)
		}
	}
}

func TestSubcommandRoutingAndHelp(t *testing.T) {
	if code, _, stderr := runCLIForTest(t, nil, ""); code != 2 || !strings.Contains(stderr, "Usage:") {
		t.Fatalf("missing command should exit 2, got code=%d stderr=%q", code, stderr)
	}
	if code, stdout, _ := runCLIForTest(t, []string{"--help"}, ""); code != 0 || !strings.Contains(stdout, "Commands:") || !strings.Contains(stdout, "usage") {
		t.Fatalf("help should exit 0 and document usage, got code=%d stdout=%q", code, stdout)
	}
	if code, _, stderr := runCLIForTest(t, []string{"unknown"}, ""); code != 2 || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("unknown command should exit 2, got code=%d stderr=%q", code, stderr)
	}
	if code, _, _ := runCLIForTest(t, []string{"drivers", "extra"}, ""); code != 2 {
		t.Fatalf("unexpected positional argument should exit 2, got %d", code)
	}
}

func TestFlagValidation(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"models missing driver", []string{"models"}},
		{"models unknown driver", []string{"models", "--driver", "missing"}},
		{"models bad flag", []string{"models", "--unknown"}},
		{"chat missing workdir", []string{"chat", "--driver", "codex", "--prompt", "hi"}},
		{"chat missing prompt", []string{"chat", "--driver", "codex", "--workdir", "."}},
		{"chat unknown driver", []string{"chat", "--driver", "missing", "--workdir", ".", "--prompt", "hi"}},
		{"history missing session", []string{"history", "--driver", "codex"}},
		{"history unknown driver", []string{"history", "--driver", "missing", "--session", "s1"}},
		{"usage missing driver", []string{"usage"}},
		{"usage unknown driver", []string{"usage", "--driver", "missing"}},
		{"usage bad flag", []string{"usage", "--driver", "antigravity", "--unknown"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runCLIForTest(t, tc.args, "")
			if code != 2 {
				t.Fatalf("expected exit 2, got %d stderr=%q", code, stderr)
			}
			if stderr == "" {
				t.Fatal("expected diagnostic on stderr")
			}
		})
	}
}

func TestRegistryDeclarations(t *testing.T) {
	defs := registeredDrivers()
	if len(defs) != 12 {
		t.Fatalf("expected 12 registered drivers, got %d", len(defs))
	}
	seen := make(map[string]bool)
	for _, def := range defs {
		if seen[def.Name] {
			t.Fatalf("duplicate driver %q", def.Name)
		}
		seen[def.Name] = true
		if def.Transport == "" {
			t.Errorf("driver %q missing transport label", def.Name)
		}
		drv := def.New(commonOptions{})
		if drv.Name() != def.Name {
			t.Errorf("driver %q Name()=%q", def.Name, drv.Name())
		}
		if drv.Declaration().Driver != def.Name {
			t.Errorf("driver %q Declaration.Driver=%q", def.Name, drv.Declaration().Driver)
		}
	}
	for _, name := range []string{"codex", "opencode", "grok", "cursor", "antigravity", "pi", "claude", "qwen", "kimi", "minimax", "goose", "mimo"} {
		if _, ok := findDriver(name); !ok {
			t.Fatalf("%s should be registered", name)
		}
	}
	if _, ok := findDriver("unknown"); ok {
		t.Fatal("unknown driver should not be registered")
	}
}

func TestRenderUsageSnapshot(t *testing.T) {
	var out bytes.Buffer
	snapshot := port.UsageQuotaSnapshot{
		UpdatedAt: time.Now().UTC(),
		Windows: []port.QuotaWindow{
			{Name: "daily", Unit: "tokens", Used: 10.5, Limit: 100, Remaining: 89.5, ResetsAt: time.Now().UTC().Add(time.Hour)},
			{Name: "weekly", Unit: "requests", Used: 3, Limit: 50, Remaining: 47},
		},
	}
	if err := renderUsage(&out, snapshot); err != nil {
		t.Fatalf("render usage: %v", err)
	}
	text := out.String()
	for _, expected := range []string{"NAME", "UNIT", "RESETS_AT", "daily", "weekly", "89.5", "-"} {
		if !strings.Contains(text, expected) {
			t.Errorf("usage output missing %q:\n%s", expected, text)
		}
	}
	out.Reset()
	if err := renderUsage(&out, port.UsageQuotaSnapshot{}); err != nil {
		t.Fatalf("render empty usage: %v", err)
	}
	if !strings.Contains(out.String(), "no quota windows") {
		t.Fatalf("unexpected empty usage output: %q", out.String())
	}
}
