package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("checkarch", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", ".", "module directory to check")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	modulePath, err := modulePathIn(*dir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "checkarch: %v\n", err)
		return 1
	}
	packages, err := listPackages(*dir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "checkarch: %v\n", err)
		return 1
	}
	violations := CheckPackages(modulePath, packages)
	if len(violations) > 0 {
		for _, violation := range violations {
			_, _ = fmt.Fprintln(stderr, violation.String())
		}
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "checkarch: %d packages checked, boundaries clean\n", len(packages))
	return 0
}

func modulePathIn(dir string) (string, error) {
	output, err := runGo(dir, "list", "-m")
	if err != nil {
		return "", err
	}
	modulePath := strings.TrimSpace(output)
	if modulePath == "" {
		return "", fmt.Errorf("empty module path in %s", dir)
	}
	return modulePath, nil
}

func listPackages(dir string) ([]Package, error) {
	output, err := runGo(dir, "list", "-json", "./...")
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(strings.NewReader(output))
	var packages []Package
	for {
		var pkg Package
		if err := decoder.Decode(&pkg); err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		packages = append(packages, pkg)
	}
	return packages, nil
}

func runGo(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
