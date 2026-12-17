---
name: zodiac-check
description: Audit a Go service or current git branch against ZodiacCore Go conventions (configuration, logging, request tracing, HTTP/Huma envelopes and errors, upstream httpclient, Redis cache, GORM pagination/sorting, and Go engineering baselines). Use when asked to check ZodiacCore compliance, audit a Go service, review a PR against ZodiacCore standards, or run 检查/体检/合规检查 on a ZodiacCore Go project.
---

# ZodiacCore Go Compliance Check

Perform a **read-only** audit of a Go service (or a branch diff) against the ZodiacCore Go conventions matching the target project's `go.mod` version, and report prioritized, evidence-backed findings.

Do **not** modify project files during the check unless the user explicitly asks to fix findings after seeing the report.

## Workflow

### 1. Determine Scope

Choose the narrowest scope that matches the user's request:
- **Branch / diff check**: when the user asks to check current changes, a PR, or a branch, inspect `git status` and `git diff` (against the base branch or `HEAD`), plus the startup/wiring files touched or relied upon by the diff.
- **Targeted check**: when the user names specific packages or directories, audit those plus relevant wiring (`cmd/`, `internal/httpserver/`, `internal/config/`, `internal/database/`).
- **Full repository check**: when the user asks to audit the whole service or no narrower scope applies.

### 2. Profile the Service and Load Version-Matched Rules

Before judging any rule, resolve the exact `zodiac-core` version used by the target project so rules stay aligned with `go.mod`:

1. Read `go.mod` to record the Go version and `github.com/TTWShell/zodiac-core` requirement (if present).
2. Resolve the module directory from the target project root:
   ```sh
   go list -m -f '{{.Version}} {{if .Replace}}{{.Replace.Dir}}{{else}}{{.Dir}}{{end}}' github.com/TTWShell/zodiac-core
   ```
3. Choose the checklist file in priority order:
   - **Primary (version-matched)**: if `<Dir>/skills/zodiac-check/references/checklist.md` exists, read and apply **that file** so the audit strictly follows the `zodiac-core` version pinned in `go.mod` (or its local `replace` checkout).
   - **Fallback**: if the project pins an older `zodiac-core` version without bundled skills, or `<Dir>` is unavailable, read this skill's own [references/checklist.md](references/checklist.md) and skip rules whose `Since` version is newer than the project's `zodiac-core` version.
4. Search Go imports across the target repository to identify which `zodiac-core` packages are adopted:
   - `config`
   - `logging`, `requestctx`
   - `response`, `transport/http`, `transport/huma`
   - `httpclient`
   - `cache`
   - `pagination`, `pagination/gorm`
   - `model`
5. Apply rules proportionally:
   - **Adopted packages**: enforce all applicable P0/P1/P2 rules strictly.
   - **Unadopted packages**: do **not** flag missing adoption solely for its own sake. Report a finding only when the service implements the same concern unsafely (for example, raw `http.DefaultClient` calls without timeouts/tracing, or string-interpolated `ORDER BY` clauses).

### 3. Run Rule Checks with Evidence

Inspect the relevant files against the loaded checklist:
- Entrypoints and wiring (`cmd/`, `internal/app/`, `internal/httpserver/`, `internal/config/`, `internal/database/`)
- Business handlers, services, repositories, and background workers within scope

Evidence rules:
- Every finding **must** cite concrete `file:line` locations and verified code facts.
- Never report a rule as failing without reading the actual code.
- Do not invent rules for features `zodiac-core` does not mandate (for example, do not require a generic `BaseRepository` or global exception handler).

### 4. Run Read-Only Baseline Commands

When auditing a Go module with a local toolchain available, run read-only verification commands (skip if the environment blocks them and note what was skipped):

```sh
gofmt -l .
go vet ./...
go mod tidy -diff
go test -race -json ./...
```

Only run tests that are safe in the current environment. Inspect `"Action":"skip"` events from `go test -json` and report skipped DB/Redis integration tests explicitly rather than treating them as executed passes.

### 5. Write the Report

Respond in the user's language using this structure:

1. **Service Profile**: module path, Go version, `zodiac-core` version, checklist source (`module cache <version>`, `local replace`, or `bundled fallback`), adopted packages, and audit scope.
2. **Verdict**: overall pass/fail (`Pass`, `Pass with warnings`, or `Needs fixes`) and counts of `P0` / `P1` / `P2` findings.
3. **Findings (P0 → P1 → P2)**:
   - Group by severity. Omit empty severity sections.
   - For each finding include: **Rule / Title**, **Location (`file:line`)**, **Observed Issue**, and **Minimal Fix**.
4. **Baseline Checks**: results of `gofmt`, `go vet`, `go mod tidy -diff`, and `go test -race` (passed, failed, or skipped).
5. **Passed Areas**: concise list of checked ZodiacCore governance areas that already comply.
