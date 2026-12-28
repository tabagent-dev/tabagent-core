package antigravity

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tabagent-dev/tabagent-core/internal/testutil/acpstub"
)

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_ANTIGRAVITY_STUB") != "1" {
		return
	}
	if hasArg(os.Args, "/usage") {
		runUsageHelper()
		os.Exit(0)
	}
	acpstub.RunIfEnv("GO_WANT_ANTIGRAVITY_STUB", acpstub.Options{
		ServerName:     "antigravity-stub",
		CurrentModelID: "antigravity-test",
		Models: []acpstub.Model{{
			ID:            "antigravity-test",
			Name:          "Antigravity Test",
			Provider:      "google",
			Description:   "stub antigravity model",
			Default:       true,
			Reasoning:     true,
			ContextWindow: 128000,
		}},
	})
}

func hasArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func runUsageHelper() {
	mode := os.Getenv("GO_WANT_ANTIGRAVITY_USAGE")
	switch mode {
	case "exit2":
		_, _ = os.Stderr.WriteString("login required: missing API key")
		os.Exit(2)
	case "badformat":
		fmt.Println("not-json")
		return
	case "timeout":
		time.Sleep(10 * time.Second)
		return
	case "zero_reset":
		fmt.Println(`{"windows":[{"name":"daily","unit":"tokens","used":10,"limit":100,"remaining":90,"resetsAt":"1970-01-01T00:00:00Z"},{"name":"weekly","unit":"requests","used":5,"limit":50,"resetsAt":0}]}`)
		return
	default:
		future := time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339)
		fmt.Printf(`{"windows":[{"name":"daily","unit":"tokens","used":100,"limit":1000,"remaining":900,"resetsAt":%q},{"name":"weekly","unit":"requests","used":50,"limit":500,"resetsAt":%q}],"updatedAt":%q,"metadata":{"plan":"budget"}}`, future, future, time.Now().UTC().Format(time.RFC3339))
	}
}

func writeUsageWrapper(t *testing.T) string {
	t.Helper()
	if strings.Contains(os.Args[0], " ") {
		t.Fatal("test binary path contains spaces; wrapper helper assumes a simple path")
	}
	dir := t.TempDir()
	path := dir + "/antigravity-stub"
	content := fmt.Sprintf(`#!/bin/sh
case " $* " in
  *" -test.run="*) exec %q "$@" ;;
  *) exec %q -test.run=TestHelperProcess -- "$@" ;;
esac
`, os.Args[0], os.Args[0])
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write wrapper: %v", err)
	}
	return path
}
