package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"

	"github.com/TTWShell/zodiac-core/internal/scaffold"
)

func TestNewCommandDefaultsToProjectName(t *testing.T) {
	corePath, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	var output bytes.Buffer
	cmd := newRootCommand("")
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"new", "demo-service", "--module", "example.com/demo-service", "--core-path", corePath})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join("demo-service", "cmd", "demo-service", "serve.go")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "go mod tidy") || !strings.Contains(output.String(), "migrations/") || !strings.Contains(output.String(), "serve") {
		t.Fatalf("missing next steps: %s", output.String())
	}
}

func TestNewCommandUsesCLIVersion(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	const version = "v0.2.1"
	cmd := newRootCommand(version)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"new", "demo", "--module", "example.com/demo", "--output", dir})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	mod, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(mod.Replace) != 0 {
		t.Fatal("release CLI generated a local replacement")
	}
	for _, requirement := range mod.Require {
		if requirement.Mod.Path == scaffold.CoreModule {
			if requirement.Mod.Version != version {
				t.Fatalf("core version = %q; want CLI version %q", requirement.Mod.Version, version)
			}
			return
		}
	}
	t.Fatal("missing core dependency")
}

func TestNewCommandRejectsInvalidArguments(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"nosuch"}, `unknown command "nosuch" for "zodiac"`},
		{[]string{"new", "--module", "example.com/demo"}, "accepts 1 arg(s)"},
		{[]string{"new", "demo"}, `required flag(s) "module" not set`},
		{[]string{"new", "demo", "extra", "--module", "example.com/demo"}, "accepts 1 arg(s)"},
		{[]string{"new", "demo", "--module", "example.com/demo", "--core-version", "v0.1.0"}, "unknown flag: --core-version"},
		{[]string{"new", "demo", "--module", "example.com/demo"}, "use --core-path"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			cmd := newRootCommand("")
			cmd.SetArgs(tc.args)
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %v", tc.want, err)
			}
			contents, err := os.ReadDir(dir)
			if err != nil || len(contents) != 0 {
				t.Fatalf("invalid command wrote files: %v, %v", contents, err)
			}
		})
	}
}
