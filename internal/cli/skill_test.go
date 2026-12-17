package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TTWShell/zodiac-core/skills"
)

func TestSkillList(t *testing.T) {
	var out bytes.Buffer
	cmd := newRootCommand("")
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"skill", "list"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "zodiac-check" {
		t.Fatalf("got %q, want %q", got, "zodiac-check")
	}
}

func TestSkillExportDefaultAndExplicit(t *testing.T) {
	wantSkill, err := skills.Files.ReadFile("zodiac-check/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	wantChecklist, err := skills.Files.ReadFile("zodiac-check/references/checklist.md")
	if err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"skill", "export", "--output"},
		{"skill", "export", "zodiac-check", "-o"},
	} {
		outDir := t.TempDir()
		var stdout bytes.Buffer
		cmd := newRootCommand("")
		cmd.SetOut(&stdout)
		cmd.SetArgs(append(args, outDir))
		if err := cmd.Execute(); err != nil {
			t.Fatalf("args=%v: %v", args, err)
		}

		gotSkill, err := os.ReadFile(filepath.Join(outDir, "zodiac-check", "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(gotSkill, wantSkill) {
			t.Fatal("exported SKILL.md does not match embedded content")
		}
		gotChecklist, err := os.ReadFile(filepath.Join(outDir, "zodiac-check", "references", "checklist.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(gotChecklist, wantChecklist) {
			t.Fatal("exported checklist.md does not match embedded content")
		}
		if !strings.Contains(stdout.String(), "zodiac-check") {
			t.Fatalf("unexpected stdout: %s", stdout.String())
		}
	}
}

func TestSkillEntryStaysThinAndLoadsVersionedWorkflow(t *testing.T) {
	entry, err := skills.Files.ReadFile("zodiac-check/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := skills.Files.ReadFile("zodiac-check/references/workflow.md"); err != nil {
		t.Fatalf("workflow.md missing: %v", err)
	}
	if !strings.Contains(string(entry), "<Ref>/workflow.md") {
		t.Fatal("SKILL.md must load references/workflow.md from the project's zodiac-core version")
	}
	for _, want := range []string{"go mod download -json", "mktemp -d", "outside the project", "bundled"} {
		if !strings.Contains(string(entry), want) {
			t.Fatalf("SKILL.md must cover %q", want)
		}
	}
	workflow, _ := skills.Files.ReadFile("zodiac-check/references/workflow.md")
	if strings.Contains(string(workflow), "go list -m") {
		t.Fatal("workflow.md must not re-resolve versions; the entry owns resolution")
	}
	if !strings.Contains(string(workflow), "Coverage Matrix") || !strings.Contains(string(workflow), "required set") {
		t.Fatal("workflow.md must define the required read set and coverage matrix")
	}
	if !strings.Contains(string(workflow), "`Needs fixes`:") || !strings.Contains(string(workflow), "data race") {
		t.Fatal("workflow.md must define verdict rules including test and data race failures")
	}
	if strings.Contains(string(entry), "### 3. Run Rule Checks") {
		t.Fatal("SKILL.md must stay a thin entry; keep the audit workflow in references/workflow.md")
	}
}

func TestSkillExportForceAndSafety(t *testing.T) {
	outDir := t.TempDir()
	target := filepath.Join(outDir, "zodiac-check")

	// Empty existing destination is accepted without --force.
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := newRootCommand("")
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"skill", "export", "-o", outDir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("export into empty dir failed: %v", err)
	}

	// Non-empty existing destination fails without --force.
	stale := filepath.Join(target, "stale.txt")
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd = newRootCommand("")
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"skill", "export", "-o", outDir})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected --force error, got %v", err)
	}

	// --force replaces directory cleanly and removes stale files.
	cmd = newRootCommand("")
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"skill", "export", "-o", outDir, "--force"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("export with --force failed: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected stale file to be removed, stat err = %v", err)
	}

	// Regular file destination is rejected even with --force.
	fileParent := t.TempDir()
	fileTarget := filepath.Join(fileParent, "zodiac-check")
	if err := os.WriteFile(fileTarget, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd = newRootCommand("")
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"skill", "export", "-o", fileParent, "--force"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "must be a directory") {
		t.Fatalf("expected file destination error, got %v", err)
	}

	// Symlink destination is rejected even with --force.
	symParent := t.TempDir()
	realDir := t.TempDir()
	if err := os.Symlink(realDir, filepath.Join(symParent, "zodiac-check")); err != nil {
		t.Fatal(err)
	}
	cmd = newRootCommand("")
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"skill", "export", "-o", symParent, "--force"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("expected symlink destination error, got %v", err)
	}
}

func TestSkillValidationErrors(t *testing.T) {
	outDir := t.TempDir()

	// Bare "zodiac skill" prints help and exits cleanly.
	var helpOut bytes.Buffer
	helpCmd := newRootCommand("")
	helpCmd.SetOut(&helpOut)
	helpCmd.SetArgs([]string{"skill"})
	if err := helpCmd.Execute(); err != nil {
		t.Fatalf("bare skill command failed: %v", err)
	}
	if !strings.Contains(helpOut.String(), "export") || !strings.Contains(helpOut.String(), "list") {
		t.Fatalf("unexpected bare skill help: %s", helpOut.String())
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"skill", "unknown"}, `unknown command "unknown" for "zodiac skill"`},
		{[]string{"skill", "export"}, `required flag(s) "output" not set`},
		{[]string{"skill", "export", "unknown", "-o", outDir}, `unknown skill "unknown"`},
		{[]string{"skill", "export", "../etc", "-o", outDir}, `unknown skill "../etc"`},
		{[]string{"skill", "export", "a", "b", "-o", outDir}, "accepts at most 1 arg(s)"},
		{[]string{"skill", "list", "extra"}, "unknown command"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			cmd := newRootCommand("")
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetArgs(tc.args)
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %v", tc.want, err)
			}
		})
	}
}
