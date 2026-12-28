package main

import (
	"bytes"
	"strings"
	"testing"
)

const testModule = "example.com/mod"

func TestCheckPackagesValidGraph(t *testing.T) {
	packages := []Package{
		{
			ImportPath: "example.com/mod/core",
			Imports:    []string{"context", "errors"},
		},
		{
			ImportPath: "example.com/mod/port",
			Imports:    []string{"context", "example.com/mod/core"},
		},
		{
			ImportPath: "example.com/mod/runtime/process",
			Imports:    []string{"context", "os/exec", "example.com/mod/core"},
		},
		{
			ImportPath: "example.com/mod/driver/alpha",
			Imports: []string{
				"context",
				"example.com/mod/core",
				"example.com/mod/port",
				"example.com/mod/runtime/process",
				"example.com/mod/internal/transport/alpha",
			},
		},
		{
			ImportPath: "example.com/mod/driver/beta",
			Imports:    []string{"example.com/mod/core"},
		},
		{
			ImportPath: "example.com/mod/conformance",
			Imports:    []string{"testing", "example.com/mod/core", "example.com/mod/port"},
		},
		{
			ImportPath: "example.com/mod/cmd/tabagent-core",
			Imports:    []string{"example.com/mod/driver/alpha"},
		},
	}
	if violations := CheckPackages(testModule, packages); len(violations) != 0 {
		t.Fatalf("expected no violations, got %v", violations)
	}
}

func TestCheckPackagesForbiddenGraphs(t *testing.T) {
	cases := []struct {
		name       string
		pkg        Package
		wantRule   string
		wantImport string
	}{
		{
			name:       "core imports driver",
			pkg:        Package{ImportPath: "example.com/mod/core", Imports: []string{"example.com/mod/driver/alpha"}},
			wantRule:   "tier1-boundary",
			wantImport: "example.com/mod/driver/alpha",
		},
		{
			name:       "port imports runtime",
			pkg:        Package{ImportPath: "example.com/mod/port", Imports: []string{"example.com/mod/runtime/process"}},
			wantRule:   "tier1-boundary",
			wantImport: "example.com/mod/runtime/process",
		},
		{
			name:       "core imports internal",
			pkg:        Package{ImportPath: "example.com/mod/core", Imports: []string{"example.com/mod/internal/transport/x"}},
			wantRule:   "tier1-boundary",
			wantImport: "example.com/mod/internal/transport/x",
		},
		{
			name:       "port imports conformance",
			pkg:        Package{ImportPath: "example.com/mod/port", Imports: []string{"example.com/mod/conformance"}},
			wantRule:   "tier1-boundary",
			wantImport: "example.com/mod/conformance",
		},
		{
			name:       "core imports cmd",
			pkg:        Package{ImportPath: "example.com/mod/core", Imports: []string{"example.com/mod/cmd/tool"}},
			wantRule:   "tier1-boundary",
			wantImport: "example.com/mod/cmd/tool",
		},
		{
			name:       "core imports external dependency",
			pkg:        Package{ImportPath: "example.com/mod/core", Imports: []string{"github.com/example/dependency"}},
			wantRule:   "tier1-stdlib",
			wantImport: "github.com/example/dependency",
		},
		{
			name:       "runtime/process imports driver",
			pkg:        Package{ImportPath: "example.com/mod/runtime/process", Imports: []string{"example.com/mod/driver/alpha"}},
			wantRule:   "runtime-boundary",
			wantImport: "example.com/mod/driver/alpha",
		},
		{
			name:       "runtime/process imports internal",
			pkg:        Package{ImportPath: "example.com/mod/runtime/process", Imports: []string{"example.com/mod/internal/transport/x"}},
			wantRule:   "runtime-boundary",
			wantImport: "example.com/mod/internal/transport/x",
		},
		{
			name:       "driver imports another driver",
			pkg:        Package{ImportPath: "example.com/mod/driver/alpha", Imports: []string{"example.com/mod/driver/beta"}},
			wantRule:   "driver-isolation",
			wantImport: "example.com/mod/driver/beta",
		},
		{
			name:       "core imports port",
			pkg:        Package{ImportPath: "example.com/mod/core", Imports: []string{"example.com/mod/port"}},
			wantRule:   "core-port-boundary",
			wantImport: "example.com/mod/port",
		},
		{
			name:       "runtime/process imports port",
			pkg:        Package{ImportPath: "example.com/mod/runtime/process", Imports: []string{"example.com/mod/port"}},
			wantRule:   "runtime-boundary",
			wantImport: "example.com/mod/port",
		},
		{
			name:       "runtime/process imports conformance",
			pkg:        Package{ImportPath: "example.com/mod/runtime/process", Imports: []string{"example.com/mod/conformance"}},
			wantRule:   "runtime-boundary",
			wantImport: "example.com/mod/conformance",
		},
		{
			name:       "runtime/process imports cmd",
			pkg:        Package{ImportPath: "example.com/mod/runtime/process", Imports: []string{"example.com/mod/cmd/tool"}},
			wantRule:   "runtime-boundary",
			wantImport: "example.com/mod/cmd/tool",
		},
		{
			name:       "conformance imports driver",
			pkg:        Package{ImportPath: "example.com/mod/conformance", Imports: []string{"example.com/mod/driver/alpha"}},
			wantRule:   "conformance-boundary",
			wantImport: "example.com/mod/driver/alpha",
		},
		{
			name:       "conformance imports internal",
			pkg:        Package{ImportPath: "example.com/mod/conformance", Imports: []string{"example.com/mod/internal/transport/x"}},
			wantRule:   "conformance-boundary",
			wantImport: "example.com/mod/internal/transport/x",
		},
		{
			name:       "conformance imports cmd",
			pkg:        Package{ImportPath: "example.com/mod/conformance", Imports: []string{"example.com/mod/cmd/tool"}},
			wantRule:   "conformance-boundary",
			wantImport: "example.com/mod/cmd/tool",
		},
		{
			name:       "conformance imports runtime",
			pkg:        Package{ImportPath: "example.com/mod/conformance", Imports: []string{"example.com/mod/runtime/process"}},
			wantRule:   "conformance-boundary",
			wantImport: "example.com/mod/runtime/process",
		},
		{
			name:       "conformance imports external dependency",
			pkg:        Package{ImportPath: "example.com/mod/conformance", Imports: []string{"github.com/example/dependency"}},
			wantRule:   "conformance-boundary",
			wantImport: "github.com/example/dependency",
		},
		{
			name:       "driver test imports another driver",
			pkg:        Package{ImportPath: "example.com/mod/driver/alpha", TestImports: []string{"example.com/mod/driver/beta"}},
			wantRule:   "driver-isolation",
			wantImport: "example.com/mod/driver/beta",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			violations := CheckPackages(testModule, []Package{tc.pkg})
			if len(violations) != 1 {
				t.Fatalf("expected one violation, got %v", violations)
			}
			if violations[0].Rule != tc.wantRule {
				t.Fatalf("rule=%q want %q", violations[0].Rule, tc.wantRule)
			}
			if violations[0].Import != tc.wantImport {
				t.Fatalf("import=%q want %q", violations[0].Import, tc.wantImport)
			}
		})
	}
}

func TestCheckPackagesAllowsSameDriverAndDeduplicatesImports(t *testing.T) {
	pkg := Package{
		ImportPath: "example.com/mod/driver/alpha",
		Imports:    []string{"example.com/mod/driver/alpha/sub"},
		TestImports: []string{
			"example.com/mod/core",
			"example.com/mod/core",
		},
	}
	violations := CheckPackages(testModule, []Package{pkg})
	if len(violations) != 0 {
		t.Fatalf("expected no violations, got %v", violations)
	}

	dup := Package{
		ImportPath:  "example.com/mod/core",
		Imports:     []string{"example.com/mod/driver/alpha", "example.com/mod/driver/alpha"},
		TestImports: []string{"example.com/mod/driver/alpha"},
	}
	violations = CheckPackages(testModule, []Package{dup})
	if len(violations) != 1 {
		t.Fatalf("expected deduplicated violation, got %v", violations)
	}
}

func TestRunCLIOnRepository(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runCLI([]string{"-dir", "../.."}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("checkarch failed: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "boundaries clean") {
		t.Fatalf("unexpected output: %q", stdout.String())
	}
}
