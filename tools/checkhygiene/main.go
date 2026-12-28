package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("checkhygiene", flag.ContinueOnError)
	flags.SetOutput(stderr)
	root := flags.String("root", ".", "repository root to check")
	checkCommits := flags.String("check-commits", "", "also check commit messages since this base ref")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	findings, err := ScanRepository(*root)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "checkhygiene: %v\n", err)
		return 1
	}
	if *checkCommits != "" {
		commitFindings, commitErr := CheckCommitsSince(*root, *checkCommits)
		if commitErr != nil {
			_, _ = fmt.Fprintf(stderr, "checkhygiene: %v\n", commitErr)
			return 1
		}
		findings = append(findings, commitFindings...)
	}
	if len(findings) > 0 {
		for _, finding := range findings {
			_, _ = fmt.Fprintln(stderr, finding.String())
		}
		return 1
	}
	if *checkCommits != "" {
		_, _ = fmt.Fprintf(stdout, "checkhygiene: repository and commits since %s are clean\n", *checkCommits)
	} else {
		_, _ = fmt.Fprintln(stdout, "checkhygiene: repository hygiene checks passed")
	}
	return 0
}
