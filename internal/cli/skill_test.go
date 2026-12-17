package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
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
	if got, want := out.String(), "zodiac-check\nzodiac-docs\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSkillExportDefaultAndExplicit(t *testing.T) {
	checkFiles := []string{"SKILL.md", "references/checklist.md", "references/workflow.md"}
	docsFiles := []string{"SKILL.md", "references/guide.md"}
	for _, tc := range []struct {
		args  []string
		name  string
		files []string
	}{
		{[]string{"skill", "export", "--output"}, "zodiac-check", checkFiles},
		{[]string{"skill", "export", "zodiac-check", "-o"}, "zodiac-check", checkFiles},
		{[]string{"skill", "export", "zodiac-docs", "-o"}, "zodiac-docs", docsFiles},
	} {
		outDir := t.TempDir()
		var stdout bytes.Buffer
		cmd := newRootCommand("")
		cmd.SetOut(&stdout)
		cmd.SetArgs(append(tc.args, outDir))
		if err := cmd.Execute(); err != nil {
			t.Fatalf("args=%v: %v", tc.args, err)
		}
		if !strings.Contains(stdout.String(), tc.name) {
			t.Fatalf("unexpected stdout: %s", stdout.String())
		}
		for _, file := range tc.files {
			path := tc.name + "/" + file
			want, err := skills.Files.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(outDir, path))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("exported %s does not match embedded content", path)
			}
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

func TestDocsSkillVersionLookup(t *testing.T) {
	entry, err := skills.Files.ReadFile("zodiac-docs/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"go list", "-mod=readonly", "github.com/TTWShell/zodiac-core", "Replace.Dir",
		"mktemp -d", "GOWORK=off", "go mod download -json",
		"skills/zodiac-docs/references/guide.md",
	} {
		if !strings.Contains(string(entry), want) {
			t.Errorf("zodiac-docs/SKILL.md is missing %q", want)
		}
	}
}

func TestDocsSkillGuidePaths(t *testing.T) {
	guide, err := skills.Files.ReadFile("zodiac-docs/references/guide.md")
	if err != nil {
		t.Fatal(err)
	}

	// The navigation table marks module-relative paths with backticks.
	codeSpan := regexp.MustCompile("`([^`]+)`")
	checked := 0
	for line := range strings.Lines(string(guide)) {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		for _, match := range codeSpan.FindAllStringSubmatch(line, -1) {
			if _, err := os.Stat(filepath.Join("..", "..", match[1])); err != nil {
				t.Errorf("zodiac-docs guide.md: %v", err)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no paths found in the zodiac-docs navigation table")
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
