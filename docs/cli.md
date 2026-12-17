# CLI installation and options

Use `zodiac new` to generate an application or
[set up `zodiac-check`](#audit-a-service-with-zodiac-check) to review an existing service.

## Install the CLI

The CLI requires Go 1.26.0 or newer.

```sh
go install github.com/TTWShell/zodiac-core/cmd/zodiac@latest
```

For a versioned installation, replace `@latest` with an available version from
[Releases](https://github.com/TTWShell/zodiac-core/releases).
Go installs the executable into `GOBIN`, or `GOPATH/bin` when `GOBIN` is unset.
Include that directory in your `PATH`.

## Generate an application

```sh
zodiac new myapp --module example.com/myapp
```

A version-installed CLI records its own ZodiacCore version in the generated
project's `go.mod`. To generate with an older core version, run the matching CLI
version. Without release tags, Go may resolve `@latest` to a
pseudo-version.

## Generation options

```text
zodiac new <name> --module <module-path> [flags]
```

| Flag | When to use it |
|---|---|
| `--module` | Set the new application's Go module path; required |
| `--output`, `-o` | Write somewhere other than `./<name>` |
| `--core-path` | Use a local ZodiacCore checkout (required when the CLI has no embedded version) |

For example, generate into a separate application directory:

```sh
zodiac new myapp --module example.com/myapp --output ../services/myapp
```

Names must start with a lowercase letter and contain lowercase letters, digits,
and single hyphens. Output directories must be absent or empty. The generator
rejects existing files and symbolic-link destinations.

Run `go mod tidy` inside the generated project to download its dependencies.

## Run the generated application's commands

Run the service from the application's directory with `MYAPP_DB_URL` set to
your PostgreSQL connection URL.

```sh
APPLICATION_ENVIRONMENT=develop go run ./cmd/myapp serve --config-dir ./config
```

`--config-dir` defaults to `config`, relative to the current working directory.
For the `myapp` project, `MYAPP_HTTP_ADDR` overrides the listener address.
Other project names use an uppercase prefix with hyphens replaced by underscores.

Add new application commands in `cmd/myapp/`, following the existing `serve.go` pattern.
Use `zodiac --help` for generator commands and `go run ./cmd/myapp --help` for application
commands.

## Audit a service with `zodiac-check`

Ask your coding agent to check a Go service for issues such as missing request
IDs, stale cache entries, or duplicate rows across pages. The agent reviews
the code and suggests fixes without editing your files. You can use it in an
existing project without generating a new service or starting the server.

### Install the skill once

[Install the CLI](#install-the-cli), then check which skills it includes.

```sh
zodiac skill list
```

If `skill` is unknown or `zodiac-check` is missing, install a CLI release
that includes it. You can keep your service's current ZodiacCore version.

Run the command for your local agent in a terminal. One installation works
across your projects. The installed `SKILL.md` is a small entry point. It loads
the audit workflow and rules from your project's ZodiacCore version, so upgrading
the dependency upgrades the check without reinstalling.

| Coding agent | Terminal command |
|---|---|
| [Codex CLI](https://developers.openai.com/codex/skills/) | `zodiac skill export --output ~/.agents/skills` |
| [Claude Code](https://code.claude.com/docs/en/skills) | `zodiac skill export --output ~/.claude/skills` |
| [Gemini CLI](https://geminicli.com/docs/cli/skills/) | `zodiac skill export --output ~/.gemini/skills` |

For other agents, pass their skills directory to `--output`. The CLI creates
the `zodiac-check` subdirectory and prints its path. To confirm the agent
found it, look for `zodiac-check` in `/skills` in Codex CLI or Claude Code,
or `/skills list` in Gemini CLI.

### Run a check

Open the directory containing your service's `go.mod` in your coding agent.
Send one of these prompts **in the agent's chat**. Replace `main` with your
base branch or `internal/user` with the package you want to check.

| Scope | Prompt |
|---|---|
| Entire service | Use zodiac-check to review this service against ZodiacCore conventions. |
| Branch | Use zodiac-check to review the changes on this branch compared with main. |
| One package | Use zodiac-check to review the internal/user package. |

You can also select the skill by typing `$zodiac-check` in Codex CLI or
`/zodiac-check` in Claude Code, followed by your request.

### Read the report

Check the scope and ZodiacCore version at the top of the report. The agent
checks the packages you use. If you see `bundled fallback`, the project's
workflow or checklist was unavailable. The agent used the installed copy and
skipped rules for newer versions.

Each finding includes a file, line number, and suggested fix. Here is an
example from a service that uses cursor pagination.

> **P1** · `internal/user/user.go:81` · With ascending IDs, `id >= ?` returns
> the cursor row again. Use `id > ?` to start after it.

Review P0 blockers first, then P1 correctness and convention issues, then
P2 consistency and performance findings. Even for a focused review, the
agent may run Go checks and tests across the module. Check which tests
ran, especially if PostgreSQL or Redis was unavailable.

### Update the skill

After upgrading the CLI, repeat your export command with `--force` to update
the installed copy. This replaces the entire `zodiac-check` directory, so
save any local edits first.
