// Command tabagent-core is the reference CLI for the tabagent-core SDK.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

const cliUsage = `Usage: tabagent-core <command> [flags]

Commands:
  drivers   List registered drivers, transports, and declared capabilities
  models    List models exposed by a driver runtime
  chat      Stream a conversation turn with approval and cancellation support
  history   Print persisted turns for a session
  usage     Read account or provider usage quota windows
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Stdin))
}

func run(args []string, stdout, stderr io.Writer, stdin io.Reader) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, cliUsage)
		return 2
	}
	switch args[0] {
	case "drivers":
		return runDrivers(args[1:], stdout, stderr)
	case "models":
		return runModels(args[1:], stdout, stderr)
	case "chat":
		return runChat(args[1:], stdout, stderr, stdin)
	case "history":
		return runHistory(args[1:], stdout, stderr)
	case "usage":
		return runUsage(args[1:], stdout, stderr)
	case "-h", "--help", "help":
		_, _ = io.WriteString(stdout, cliUsage)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		_, _ = io.WriteString(stderr, cliUsage)
		return 2
	}
}

type commonFlags struct {
	driver  string
	binary  string
	baseURL string
	workdir string
	sdkPath string
}

func addCommonFlags(fs *flag.FlagSet, cf *commonFlags) {
	fs.StringVar(&cf.driver, "driver", "", "registered driver name")
	fs.StringVar(&cf.binary, "binary", "", "override agent CLI binary path")
	fs.StringVar(&cf.baseURL, "base-url", "", "connect to an existing HTTP runtime URL")
	fs.StringVar(&cf.workdir, "workdir", "", "working directory for the runtime and session")
	fs.StringVar(&cf.sdkPath, "sdk-path", "", "path to the Claude Agent SDK package for the claude driver")
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string, stderr io.Writer) (bool, int) {
	if err := fs.Parse(args); err != nil {
		return false, 2
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "unexpected argument %q\n", fs.Arg(0))
		return false, 2
	}
	return true, 0
}
