
# ZodiacCore Go Compliance Check

Perform a **read-only** audit of a Go service (or a branch diff) against the ZodiacCore Go conventions matching the target project's `go.mod` version, and report prioritized, evidence-backed findings.

Do **not** modify project files during the check unless the user explicitly asks to fix findings after seeing the report.

## Workflow

### 1. Determine Scope

Choose the narrowest scope that matches the user's request:
- **Branch / diff check**: when the user asks to check current changes, a PR, or a branch, inspect `git status` and `git diff` (against the base branch or `HEAD`), plus the startup/wiring files touched or relied upon by the diff.
- **Targeted check**: when the user names specific packages or directories, audit those plus relevant wiring (`cmd/`, `internal/httpserver/`, `internal/config/`, `internal/database/`).
- **Full repository check**: when the user asks to audit the whole service or no narrower scope applies.

Whatever the scope, always read the **required set** so results are comparable across runs and reviewers: `go.mod`, the entrypoints under `cmd/`, the composition root (for example `internal/app/`), `internal/config/`, the HTTP router/server wiring, and the database module. For branch and targeted checks, also read one sibling business module as the consistency reference (see Architecture rules in the checklist). Record in the report any required file that does not exist.

### 2. Profile the Service and Load Version-Matched Rules

Before judging any rule, resolve the exact `zodiac-core` version used by the target project so rules stay aligned with `go.mod`:

1. Read `go.mod` to record the Go version and `github.com/TTWShell/zodiac-core` requirement (if present).
2. Take the resolved `zodiac-core` version and the workflow/checklist sources from the entry `SKILL.md`; do not resolve them again.
3. Apply the checklist file selected by the entry `SKILL.md` (and its `Since` filtering, if the bundled fallback was used). Do not re-select or switch checklist sources here.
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

### 2b. Classify the Project Profile

Classify the project from what you read and record it in the report:
- `scaffold-conformant`: layout and wiring follow the `zodiac new` template (`cmd/` + `internal/app` composition root + one module per feature).
- `custom-wiring`: uses ZodiacCore packages but wires the application in its own way.
- `library-only`: imports a few ZodiacCore packages into an existing service.

Architecture rules in the checklist are **recommendations**: apply them fully to `scaffold-conformant`, report deviations as P2 notes for `custom-wiring`, and skip them (mark `N/A`) for `library-only`. Never fail a project for choosing a different architecture. Do check that business modules are **consistent with each other**.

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

1. **Service Profile**: project profile (see 2b), module path, Go version, `zodiac-core` version, checklist source (`module cache <version>`, `local replace`, or `bundled fallback`), adopted packages, and audit scope.
2. **Verdict**: overall pass/fail (`Pass`, `Pass with warnings`, or `Needs fixes`) and counts of `P0` / `P1` / `P2` findings.
   - `Needs fixes`: any `P0` or `P1` finding, or `go test -race` fails to build, fails a test, or detects a data race (even when an older checklist grades baseline failures as `P2`).
   - `Pass with warnings`: no `P0`/`P1` findings and no test or race failures, with one or more `P2` findings.
   - `Pass`: zero `P0`/`P1`/`P2` findings and no executed baseline failures.
   - Environment-blocked commands or conditionally skipped tests (such as DB/Redis integration tests) do not by themselves trigger `Needs fixes`; report them separately in **Baseline Checks** and **Coverage Matrix**.
3. **Findings (P0 → P1 → P2)**:
   - Group by severity. Omit empty severity sections.
   - For each finding include: **Rule / Title**, **Location (`file:line`)**, **Observed Issue**, and **Minimal Fix**.
4. **Baseline Checks**: results of `gofmt`, `go vet`, `go mod tidy -diff`, and `go test -race` (passed, failed, or skipped).
5. **Passed Areas**: concise list of checked ZodiacCore governance areas that already comply.
6. **Coverage Matrix**: one row per checklist section (and per architecture rule): `Passed`, `Violated`, `N/A` (with reason, for example package not adopted or profile `library-only`), or `Not inspected` (with reason, for example outside the requested scope or blocked command). Never imply a rule passed when it was not inspected.
