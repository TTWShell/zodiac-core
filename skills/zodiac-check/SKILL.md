---
name: zodiac-check
description: Audit a Go service or current git branch against ZodiacCore Go conventions (configuration, logging, request tracing, HTTP/Huma envelopes and errors, upstream httpclient, Redis cache, GORM pagination/sorting, and Go engineering baselines). Use when asked to check ZodiacCore compliance, audit a Go service, review a PR against ZodiacCore standards, or run 检查/体检/合规检查 on a ZodiacCore Go project.
---

# ZodiacCore Go Compliance Check (entry)

This is a thin, stable entry point. The audit workflow and rules are versioned with `zodiac-core` and loaded at run time, so upgrading the project's `zodiac-core` dependency upgrades the audit. Do not audit from this file alone. This file owns all version resolution, file selection, and fallback; `workflow.md` must not redo them.

## Load the version-matched workflow

1. From the target project root, resolve the pinned module:
   ```sh
   go list -m -f '{{.Version}} {{if .Replace}}{{.Replace.Dir}}{{else}}{{.Dir}}{{end}}' github.com/TTWShell/zodiac-core
   ```
2. If the version is printed but `<Dir>` is empty (dependency not downloaded yet, for example a fresh clone), download that exact version **from a temporary directory outside the project** so the project's `go.mod` and `go.sum` are never touched, and read `Dir` from the JSON result:
   ```sh
   cd "$(mktemp -d)" && go mod download -json github.com/TTWShell/zodiac-core@<Version>
   ```
   - Never run `go mod download` (or `go get`, `go mod tidy`) inside the target project for this purpose; it can create or rewrite `go.sum`.
   - If the download fails or is blocked (no network, sandbox, private proxy), skip it and use the bundled fallback below. State the reason in the report.
3. Let `<Ref>` be `<Dir>/skills/zodiac-check/references`. Select each file independently:
   - `<Ref>/workflow.md` — the audit workflow and report format.
   - `<Ref>/checklist.md` — the rules.
   - If a file is missing in `<Ref>` (older `zodiac-core`, no module found, or `<Dir>` unavailable), use this skill's own copy in [references/](references/) instead.
   - Only when using the **bundled** checklist, skip rules whose `Since` version is newer than the project's `zodiac-core` version.
4. Read the selected `workflow.md` and **follow it**, applying the selected checklist. Pass along: the resolved version, the source of each file (`module cache <version>`, `local replace`, or `bundled fallback`, plus the fallback reason if any).

Stay **read-only** unless the user asks for fixes after seeing the report.
