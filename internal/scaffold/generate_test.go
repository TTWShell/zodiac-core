package scaffold

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

func readModule(t *testing.T, dir string) *modfile.File {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	mod, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		t.Fatal(err)
	}
	return mod
}

func TestGenerateStandaloneProject(t *testing.T) {
	for _, destination := range []string{"new", "empty"} {
		t.Run(destination, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "service")
			if destination == "empty" {
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			got, err := Generate(Options{Name: "demo-service", Module: "example.com/team/demo/v2", Output: dir, CoreVersion: "v0.1.0"})
			if err != nil || got != dir {
				t.Fatalf("output = %q, error = %v; want %q", got, err, dir)
			}
			for path, content := range map[string]string{
				"cmd/demo-service/main.go":                "logging.New",
				"cmd/demo-service/root.go":                "",
				"cmd/demo-service/serve.go":               `"example.com/team/demo/v2/internal/app"`,
				"internal/app/app.go":                     "userhttp.Module",
				"internal/database/database.go":           "NowFunc",
				"internal/httpserver/module.go":           "fx.Private",
				"internal/httpserver/server.go":           "",
				"internal/httpserver/router.go":           "",
				"internal/health/health.go":               "",
				"internal/health/module.go":               "fx.Invoke(Register)",
				"internal/user/user.go":                   "User retrieved",
				"internal/user/userhttp/http.go":          "/users/{id}",
				"internal/user/userhttp/http_test.go":     "TestListUsersRejectsOversizedPage",
				"internal/user/module.go":                 "fx.Provide(NewService)",
				"internal/config/config.go":               "DEMO_SERVICE_HTTP_ADDR",
				"migrations/000001_create_users.up.sql":   "CREATE TABLE users",
				"migrations/000001_create_users.down.sql": "DROP TABLE users;",
				"config/app.yaml":                         "",
				"config/app.develop.yaml":                 "",
				"config/app.testing.yaml":                 "",
				"config/app.production.yaml":              "",
				".gitignore":                              "",
				"README.md":                               "migrate -path migrations",
			} {
				data, err := os.ReadFile(filepath.Join(dir, path))
				if err != nil || !strings.Contains(string(data), content) {
					t.Errorf("%s: missing file or content %q (read error: %v)", path, content, err)
				}
			}
			mod := readModule(t, dir)
			if mod.Module.Mod.Path != "example.com/team/demo/v2" || len(mod.Replace) != 0 {
				t.Fatal("release project must use the requested module without local replacements")
			}
			foundCore := false
			for _, requirement := range mod.Require {
				if requirement.Mod.Path == CoreModule && requirement.Mod.Version == "v0.1.0" {
					foundCore = true
				}
			}
			if !foundCore {
				t.Fatal("missing selected core version")
			}
		})
	}
}

func TestLocalCoreDependencyIsExplicitAndQuoted(t *testing.T) {
	base := t.TempDir()
	core := filepath.Join(base, "core checkout")
	if err := os.Mkdir(core, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(core, "go.mod"), []byte("module "+CoreModule+"\n\ngo 1.26.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := Generate(Options{
		Name: "demo", Module: "example.com/demo", Output: filepath.Join(base, "demo"),
		CorePath: core, CoreVersion: "v0.2.1+dirty",
	})
	if err != nil {
		t.Fatal(err)
	}
	mod := readModule(t, dir)
	if len(mod.Replace) != 1 || mod.Replace[0].Old.Path != CoreModule || mod.Replace[0].New.Path != core {
		t.Fatalf("incorrect local replacement: %v", mod.Replace)
	}
	for _, dependency := range mod.Require {
		if dependency.Mod.Path == CoreModule && dependency.Mod.Version == "v0.0.0" {
			return
		}
	}
	t.Fatal("missing v0.0.0 requirement for local core")
}

func TestGenerateRejectsInvalidInputsBeforeWriting(t *testing.T) {
	for _, tc := range []struct {
		name, project, module, version, want string
	}{
		{"unsafe name", "../escape", "example.com/demo", "v0.1.0", "invalid project name"},
		{"invalid name", "demo--service", "example.com/demo", "v0.1.0", "invalid project name"},
		{"missing module", "demo", "", "v0.1.0", "invalid module path"},
		{"invalid module", "demo", "example.com/demo\nrequire malicious v1.0.0", "v0.1.0", "invalid module path"},
		{"core as business module", "demo", CoreModule, "v0.1.0", "business module must differ"},
		{"missing version", "demo", "example.com/demo", "", "no published core version"},
		{"invalid version", "demo", "example.com/demo", "latest", "canonical Go module version"},
		{"wrong major", "demo", "example.com/demo", "v2.0.0", "invalid core version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "service")
			_, err := Generate(Options{Name: tc.project, Module: tc.module, Output: dir, CoreVersion: tc.version})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %v", tc.want, err)
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Fatalf("invalid input created an output directory: %v", err)
			}
		})
	}
}

func TestGeneratePreservesExistingFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".existing")
	if err := os.WriteFile(path, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Generate(Options{Name: "demo", Module: "example.com/demo", Output: dir, CoreVersion: "v0.1.0"})
	if err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("expected nonempty directory error, got %v", err)
	}
	contents, err := os.ReadDir(dir)
	if err != nil || len(contents) != 1 {
		t.Fatalf("existing directory changed: %v, %v", contents, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "keep me" {
		t.Fatalf("existing file changed: %q, %v", data, err)
	}
}

func TestGenerateRejectsSymlinkDestination(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := Generate(Options{Name: "demo", Module: "example.com/demo", Output: link, CoreVersion: "v0.1.0"}); err == nil {
		t.Fatal("expected symlink destination to fail")
	}
	contents, err := os.ReadDir(target)
	if err != nil || len(contents) != 0 {
		t.Fatalf("symlink target was modified: %v, %v", contents, err)
	}
}

func TestWriteFailureRemovesOnlyNewFiles(t *testing.T) {
	dir := t.TempDir()
	err := writeProject(dir, []entry{
		{path: "cmd", isDir: true},
		{path: "cmd/root.go", data: []byte("first")},
		{path: "cmd/root.go", data: []byte("conflict")},
	})
	if err == nil {
		t.Fatal("expected exclusive-create conflict")
	}
	contents, err := os.ReadDir(dir)
	if err != nil || len(contents) != 0 {
		t.Fatalf("partial output was not cleaned up: %v, %v", contents, err)
	}
}

func TestGeneratedMigrationsArePairedSQL(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "service")
	if _, err := Generate(Options{Name: "demo", Module: "example.com/demo", Output: dir, CoreVersion: "v0.1.0"}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("expected at least one migration pair")
	}
	pattern := regexp.MustCompile(`^(\d+)_([a-z0-9_]+)\.(up|down)\.sql$`)
	type pair struct{ up, down bool }
	versions := make(map[string]pair)
	for _, entry := range entries {
		if entry.IsDir() {
			t.Fatalf("unexpected directory in migrations/: %s", entry.Name())
		}
		match := pattern.FindStringSubmatch(entry.Name())
		if match == nil {
			t.Fatalf("invalid migration filename %q", entry.Name())
		}
		body, err := os.ReadFile(filepath.Join(dir, "migrations", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(body)) == "" {
			t.Fatalf("migration file %q is empty", entry.Name())
		}
		key := match[1] + "_" + match[2]
		p := versions[key]
		if match[3] == "up" {
			p.up = true
		} else {
			p.down = true
		}
		versions[key] = p
	}
	for key, p := range versions {
		if !p.up || !p.down {
			t.Fatalf("migration %q must have both .up.sql and .down.sql", key)
		}
	}
}
