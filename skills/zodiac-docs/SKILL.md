---
name: zodiac-docs
description: "Use the project's ZodiacCore Go version to answer usage questions, troubleshoot behavior, or implement features in services using github.com/TTWShell/zodiac-core (接入、加接口、分页、缓存、排错、升级). For a compliance audit or branch check, use zodiac-check."
---

# ZodiacCore Go development

Stay read-only for questions and diagnoses. For implementation requests, check
the relevant API before editing and keep changes within the requested scope.

## Locate the project's ZodiacCore source

Run this in the Go module containing the code you are working on.

```sh
go list -mod=readonly -m -json github.com/TTWShell/zodiac-core
```

- Use `Dir` as the source root. For a replacement, use `Replace.Dir` and
  the replacement's path and version. A local checkout or workspace module
  represents the code on disk, even if `go.mod` also names a release.
- If the selected module has a version but no source directory, download
  that exact module outside the project and read `Dir` from the JSON.
  Substitute the effective module path and version in this command.

  ```sh
  (cd "$(mktemp -d)" && GOWORK=off go mod download -json '<module>@<version>')
  ```

- If the user names a release explicitly, use that release for the lookup
  and fetch it with the same `go mod download -json` command when it is not
  cached. For migrations, distinguish the installed version from the target.
- If source is unavailable, use the matching release at
  `https://ttwshell.github.io/zodiac-core/<version>/` when available.
  Never substitute the CLI version or `latest` for a project's existing
  dependency. If the project does not depend on `zodiac-core` yet and no
  version was named, either ask for the target release or state clearly
  that you are answering from the bundled guide or latest docs. If a
  missing version or source matters to the answer, state the gap and ask
  for what you need.

## Find the relevant evidence

Read `skills/zodiac-docs/references/guide.md` under the resolved source root.
If absent, use the [bundled guide](references/guide.md) for navigation.
Verify every API against the selected version. Keep dependency files unchanged
during lookup.
