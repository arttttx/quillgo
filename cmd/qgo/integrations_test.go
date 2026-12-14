package main

import (
	"os/exec"
	"runtime"
	"testing"
)

// Rule files in integrations/ are generated from skills/quillgo/SKILL.md;
// fail if someone edited the skill without regenerating them.
func TestIntegrationsUpToDate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("generate.sh needs a POSIX shell")
	}
	out, err := exec.Command("sh", "../../integrations/generate.sh", "-check").CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
