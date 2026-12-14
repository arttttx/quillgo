package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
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

// Frontmatter values must stay valid YAML: an unquoted value containing ": "
// is parsed as a nested mapping and breaks skill loading in every agent.
func TestSkillFrontmatterYAML(t *testing.T) {
	data, err := os.ReadFile("../../skills/quillgo/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(string(data), "---\n", 3)
	if len(parts) != 3 || parts[0] != "" {
		t.Fatal("SKILL.md must start with a --- frontmatter block")
	}
	for _, line := range strings.Split(strings.TrimSpace(parts[1]), "\n") {
		_, val, ok := strings.Cut(line, ": ")
		if !ok {
			t.Fatalf("bad frontmatter line %q", line)
		}
		if !strings.HasPrefix(val, `"`) && (strings.Contains(val, ": ") || strings.Contains(val, " #")) {
			t.Errorf("frontmatter value must be quoted: %q", line)
		}
	}
}
