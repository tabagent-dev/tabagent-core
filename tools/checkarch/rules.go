package main

import (
	"fmt"
	"strings"
)

// Package mirrors the subset of `go list -json` output used for boundary checks.
type Package struct {
	ImportPath   string
	Imports      []string
	TestImports  []string
	XTestImports []string
}

// Violation describes one forbidden package dependency.
type Violation struct {
	Package string
	Import  string
	Rule    string
	Reason  string
}

func (v Violation) String() string {
	return fmt.Sprintf("%s -> %s: %s (%s)", v.Package, v.Import, v.Reason, v.Rule)
}

func packageRel(modulePath, importPath string) string {
	if importPath == modulePath {
		return ""
	}
	prefix := modulePath + "/"
	if strings.HasPrefix(importPath, prefix) {
		return strings.TrimPrefix(importPath, prefix)
	}
	return ""
}

func isTree(rel, root string) bool {
	return rel == root || strings.HasPrefix(rel, root+"/")
}

func isExternal(importPath string) bool {
	first := importPath
	if idx := strings.IndexByte(importPath, '/'); idx >= 0 {
		first = importPath[:idx]
	}
	return strings.Contains(first, ".")
}

func driverName(rel string) string {
	parts := strings.Split(rel, "/")
	if len(parts) < 2 || parts[0] != "driver" {
		return ""
	}
	return parts[1]
}

func forbiddenForTierOne(impRel string) (string, bool) {
	forbidden := []string{"driver", "internal", "runtime", "conformance", "cmd"}
	for _, root := range forbidden {
		if isTree(impRel, root) {
			return root, true
		}
	}
	return "", false
}

// CheckPackages evaluates one-way package dependency boundaries.
func CheckPackages(modulePath string, packages []Package) []Violation {
	modulePath = strings.TrimSuffix(modulePath, "/")
	var violations []Violation
	for _, pkg := range packages {
		rel := packageRel(modulePath, pkg.ImportPath)
		display := rel
		if display == "" {
			display = pkg.ImportPath
		}
		seen := make(map[string]bool)
		for _, imp := range allImports(pkg) {
			if seen[imp] {
				continue
			}
			seen[imp] = true
			impRel := packageRel(modulePath, imp)
			if reason, rule := classifyViolation(rel, impRel, imp); reason != "" {
				violations = append(violations, Violation{
					Package: display,
					Import:  imp,
					Rule:    rule,
					Reason:  reason,
				})
			}
		}
	}
	return violations
}

func allImports(pkg Package) []string {
	total := len(pkg.Imports) + len(pkg.TestImports) + len(pkg.XTestImports)
	imports := make([]string, 0, total)
	imports = append(imports, pkg.Imports...)
	imports = append(imports, pkg.TestImports...)
	imports = append(imports, pkg.XTestImports...)
	return imports
}

func classifyCoreViolation(impRel, imp string) (string, string) {
	if isTree(impRel, "port") {
		return "core must not import port", "core-port-boundary"
	}
	if root, ok := forbiddenForTierOne(impRel); ok {
		return "tier-one package must not import " + root, "tier1-boundary"
	}
	if impRel == "" && isExternal(imp) {
		return "tier-one package must use only the standard library", "tier1-stdlib"
	}
	return "", ""
}

func classifyRuntimeProcessViolation(impRel, imp string) (string, string) {
	forbidden := []string{"driver", "internal", "port", "conformance", "cmd"}
	for _, root := range forbidden {
		if isTree(impRel, root) {
			return "runtime/process must not import " + root, "runtime-boundary"
		}
	}
	if impRel == "" && isExternal(imp) {
		return "runtime/process must use only the standard library", "runtime-stdlib"
	}
	return "", ""
}

func classifyConformanceViolation(impRel, imp string) (string, string) {
	if impRel == "" {
		if isExternal(imp) {
			return "conformance must use only the standard library, core, and port", "conformance-boundary"
		}
		return "", ""
	}
	if isTree(impRel, "core") || isTree(impRel, "port") {
		return "", ""
	}
	return "conformance must not import " + impRel, "conformance-boundary"
}

func classifyViolation(rel, impRel, imp string) (string, string) {
	if rel == "core" {
		return classifyCoreViolation(impRel, imp)
	}
	if rel == "port" {
		if root, ok := forbiddenForTierOne(impRel); ok {
			return "tier-one package must not import " + root, "tier1-boundary"
		}
		if impRel == "" && isExternal(imp) {
			return "tier-one package must use only the standard library", "tier1-stdlib"
		}
	}
	if isTree(rel, "runtime/process") {
		return classifyRuntimeProcessViolation(impRel, imp)
	}
	if isTree(rel, "conformance") {
		return classifyConformanceViolation(impRel, imp)
	}
	if strings.HasPrefix(rel, "driver/") {
		callerDriver := driverName(rel)
		if importedDriver := driverName(impRel); importedDriver != "" && importedDriver != callerDriver {
			return "driver packages must not import each other", "driver-isolation"
		}
	}
	return "", ""
}
