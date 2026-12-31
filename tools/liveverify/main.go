// Command liveverify runs a sanitized six-step live verification loop against
// any registered driver inside an isolated work directory.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/tabagent-dev/tabagent-core/core"
	"github.com/tabagent-dev/tabagent-core/driver/antigravity"
	"github.com/tabagent-dev/tabagent-core/driver/claude"
	"github.com/tabagent-dev/tabagent-core/driver/codex"
	"github.com/tabagent-dev/tabagent-core/driver/cursor"
	"github.com/tabagent-dev/tabagent-core/driver/goose"
	"github.com/tabagent-dev/tabagent-core/driver/grok"
	"github.com/tabagent-dev/tabagent-core/driver/kimi"
	"github.com/tabagent-dev/tabagent-core/driver/mimo"
	"github.com/tabagent-dev/tabagent-core/driver/minimax"
	"github.com/tabagent-dev/tabagent-core/driver/opencode"
	"github.com/tabagent-dev/tabagent-core/driver/pi"
	"github.com/tabagent-dev/tabagent-core/driver/qwen"
)

const cliUsage = `Usage: liveverify --driver <name> --workdir <dir> [flags]

Drivers: codex, opencode, grok, cursor, antigravity, pi, claude, qwen, kimi, minimax, goose, mimo

Flags:
  --model <id>       budget-controlled model identifier
  --effort <level>   reasoning effort level
  --binary <path>    override agent CLI binary path
  --base-url <url>   connect to an existing HTTP runtime URL
  --sdk-path <dir>   path to the Claude Agent SDK package
  --report <json>    write sanitized JSON and Markdown reports
`

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

func buildDriver(opts Options) (core.Driver, error) {
	switch opts.Driver {
	case "codex":
		return codex.New(codex.Config{Binary: opts.Binary, WorkDir: opts.WorkDir}), nil
	case "opencode":
		return opencode.New(opencode.Config{Binary: opts.Binary, BaseURL: opts.BaseURL, WorkDir: opts.WorkDir}), nil
	case "grok":
		return grok.New(grok.Config{Binary: opts.Binary, WorkDir: opts.WorkDir}), nil
	case "cursor":
		return cursor.New(cursor.Config{Binary: opts.Binary, WorkDir: opts.WorkDir}), nil
	case "antigravity":
		return antigravity.New(antigravity.Config{Binary: opts.Binary, WorkDir: opts.WorkDir}), nil
	case "pi":
		return pi.New(pi.Config{Binary: opts.Binary, WorkDir: opts.WorkDir}), nil
	case "claude":
		return claude.New(claude.Config{CLIBinary: opts.Binary, SDKPath: opts.SDKPath, WorkDir: opts.WorkDir}), nil
	case "qwen":
		return qwen.New(qwen.Config{Binary: opts.Binary, WorkDir: opts.WorkDir}), nil
	case "kimi":
		return kimi.New(kimi.Config{Binary: opts.Binary, WorkDir: opts.WorkDir}), nil
	case "minimax":
		return minimax.New(minimax.Config{Binary: opts.Binary, WorkDir: opts.WorkDir}), nil
	case "goose":
		return goose.New(goose.Config{Binary: opts.Binary, WorkDir: opts.WorkDir}), nil
	case "mimo":
		return mimo.New(mimo.Config{Binary: opts.Binary, WorkDir: opts.WorkDir}), nil
	default:
		return nil, fmt.Errorf("unknown driver %q", opts.Driver)
	}
}

func parseOptions(fs *flag.FlagSet, opts *Options) {
	fs.StringVar(&opts.Driver, "driver", "", "registered driver name")
	fs.StringVar(&opts.WorkDir, "workdir", "", "isolated temporary working directory")
	fs.StringVar(&opts.Model, "model", "", "model identifier")
	fs.StringVar(&opts.Effort, "effort", "", "reasoning effort level")
	fs.StringVar(&opts.Binary, "binary", "", "override agent CLI binary path")
	fs.StringVar(&opts.BaseURL, "base-url", "", "connect to an existing HTTP runtime URL")
	fs.StringVar(&opts.SDKPath, "sdk-path", "", "path to the Claude Agent SDK package")
	fs.StringVar(&opts.ReportPath, "report", "", "path for the sanitized JSON report")
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("liveverify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts Options
	parseOptions(fs, &opts)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "unexpected argument %q\n\n%s", fs.Arg(0), cliUsage)
		return 2
	}
	if opts.Driver == "" || opts.WorkDir == "" {
		_, _ = fmt.Fprintf(stderr, "--driver and --workdir are required\n\n%s", cliUsage)
		return 2
	}
	drv, err := buildDriver(opts)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "%v\n", err)
		return 2
	}
	if err := os.MkdirAll(opts.WorkDir, 0o700); err != nil {
		_, _ = fmt.Fprintf(stderr, "prepare workdir: %v\n", err)
		return 1
	}
	report := runVerification(context.Background(), drv, opts)
	if opts.ReportPath != "" {
		if err := writeReportFiles(report, opts.ReportPath); err != nil {
			_, _ = fmt.Fprintf(stderr, "write report: %v\n", err)
			return 1
		}
		_, _ = io.WriteString(stdout, report.Markdown())
	} else {
		data, err := report.JSON()
		if err == nil {
			_, _ = stdout.Write(data)
			_, _ = io.WriteString(stdout, "\n")
		}
		_, _ = io.WriteString(stdout, report.Markdown())
	}
	if report.Status != statusPassed {
		return 1
	}
	return 0
}
