# CLI installation and options

Use `zodiac new` to generate an application. In an existing service, you can
[install agent skills](#install-agent-skills) to get help writing code or
reviewing changes.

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

## Install agent skills

Choose [`zodiac-docs`](#develop-with-zodiac-docs) for usage questions and
implementation help or [`zodiac-check`](#audit-a-service-with-zodiac-check)
for a read-only review. You can install both.

[Install the CLI](#install-the-cli), then check which skills it includes.

```sh
zodiac skill list
```

If the skill you want is missing, install a CLI release that includes it.
You can keep your service's current ZodiacCore version.

If you use both Go and Python, [install `zodiac-docs` per project](#use-zodiac-docs-with-go-and-python).
For a user-wide installation in Codex CLI, run the command for each skill you want.

```sh
zodiac skill export zodiac-docs -o ~/.agents/skills
zodiac skill export zodiac-check -o ~/.agents/skills
```

For another agent, change the output directory (`-o` or `--output`).
Omitting the skill name exports only `zodiac-check`.

| Coding agent | Skills directory | Confirm installation |
|---|---|---|
| [Codex CLI](https://developers.openai.com/codex/skills/) | `~/.agents/skills` | `/skills` |
| [Claude Code](https://code.claude.com/docs/en/skills) | `~/.claude/skills` | `/skills` |
| [Gemini CLI](https://geminicli.com/docs/cli/skills/) | `~/.gemini/skills` | `/skills list` |

Each skill follows the ZodiacCore version used by the project you open.
Upgrading the dependency picks up the new version's guidance automatically.
If the installed entry point changes, upgrade the CLI and repeat the relevant
export command with `--force`. This replaces the entire named skill directory.

### Use `zodiac-docs` with Go and Python

Both versions use the name `zodiac-docs`. Install each in its own repository.
If you already have a user-wide copy, move it out of the agent's skills
directory so the agent can find just the project's version.

For Codex CLI, run the Go CLI from the Go repository root.

```sh
zodiac skill export zodiac-docs -o .agents/skills
```

From the Python repository root, use the project's Python CLI
(`zodiac-core[zodiac]`) to install its skills.

```sh
uv run zodiac skills install
```

For Claude Code, use `-o .claude/skills` in Go and add `--agent claude` in Python.
For Gemini CLI, use `-o .gemini/skills` and `--agent gemini`.

## Develop with `zodiac-docs`

[Install `zodiac-docs`](#install-agent-skills) and open your Go module in
your coding agent. Type `$zodiac-docs` in Codex CLI or
`/zodiac-docs` in Claude Code, followed by a question or a change request.

| Goal | Example prompt |
|---|---|
| Check an API before using it | Does our version support cursor pagination? Show me how to fetch the next page. |
| Troubleshoot a response | Why does an unsupported sort field return 500? Explain without editing files. |
| Implement a feature | Add a ticket lookup endpoint following our existing modules. Map missing tickets to 404 and test the response. |

The agent checks the matching guides, Go source, tests and templates.
Questions are read-only. For changes, it follows your project's layout and
uses the APIs available in your version. If the module is missing from the
Go cache, the agent can download the selected version in a temporary directory.

## Audit a service with `zodiac-check`

Ask your coding agent to check a Go service for issues such as missing request
IDs, stale cache entries, or duplicate rows across pages. The agent reviews
the code and suggests fixes without editing your files. You can use it in an
existing project without generating a new service or starting the server.

[Install `zodiac-check`](#install-agent-skills) once for your coding agent.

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
