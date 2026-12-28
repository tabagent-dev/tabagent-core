package claudebridge

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBridgeScriptSyntaxWithNodeCheck(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available on PATH")
	}
	script := Script()
	if len(script) == 0 {
		t.Fatal("embedded bridge script is empty")
	}
	path := filepath.Join(t.TempDir(), "bridge.mjs")
	if err := os.WriteFile(path, script, 0o600); err != nil {
		t.Fatalf("write bridge script: %v", err)
	}
	cmd := exec.Command(node, "--check", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node --check failed: %v\n%s", err, string(out))
	}
}
