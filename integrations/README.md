# QuillGo for AI coding agents

Models don't know QuillGo out of the box. Without help they write plain `if err != nil`, which is valid but saves nothing. The fix is a short skill of about 900 tokens covering syntax, semantics, compile errors and the CLI. Install it once, and the agent writes `?` code and checks it with `qgo check`.

The canonical skill is [`skills/quillgo/SKILL.md`](../skills/quillgo/SKILL.md). It uses the open Agent Skills format: a folder with a `SKILL.md` whose frontmatter has `name` and `description`. Most agents read this format directly. For tools that use rules instead of skills, this directory holds generated rule files scoped to `**/*.qgo`.

You also need `qgo` itself:

```sh
go install github.com/arttttx/quillgo/cmd/qgo@latest
```

## Claude Code

Install it as a plugin, in one step:

```
/plugin install quillgo --marketplace arttttx/quillgo
```

Or in two steps:

```
/plugin marketplace add arttttx/quillgo
/plugin install quillgo@quillgo
```

The skill then loads automatically when you work with `.qgo` files. You can also call it explicitly as `/quillgo:quillgo`. `/plugin update` pulls new versions.

Without the plugin system, copy the file instead:

```sh
mkdir -p ~/.claude/skills/quillgo
curl -fsSL https://raw.githubusercontent.com/arttttx/quillgo/main/skills/quillgo/SKILL.md \
  -o ~/.claude/skills/quillgo/SKILL.md
```

For a single project, use `.claude/skills/quillgo/SKILL.md` in that repo instead of `~/.claude/...`.

## Codex, Cursor, GitHub Copilot, Gemini CLI, Windsurf, opencode, Zed

All of these read skills from the shared `~/.agents/skills` directory, or from `.agents/skills` inside a project:

```sh
mkdir -p ~/.agents/skills/quillgo
curl -fsSL https://raw.githubusercontent.com/arttttx/quillgo/main/skills/quillgo/SKILL.md \
  -o ~/.agents/skills/quillgo/SKILL.md
```

With GitHub CLI 2.90 or newer, `gh skill` installs it for a specific agent:

```sh
gh skill install arttttx/quillgo quillgo --agent codex --scope user
# --agent: claude-code, codex, cursor, gemini-cli, cline, opencode, devin, ...
```

Each tool also has its own installer:

| Tool | Own installer / location |
|---|---|
| Codex | `$skill-installer` inside Codex. Older builds read `~/.codex/skills/quillgo/SKILL.md` |
| Cursor | `~/.cursor/skills/quillgo/SKILL.md` or `.cursor/skills/` in a project |
| GitHub Copilot | `gh skill install arttttx/quillgo quillgo`, or `.github/skills/quillgo/` in a project |
| Gemini CLI | `gemini skills install https://github.com/arttttx/quillgo.git --path skills/quillgo` |
| Windsurf | `~/.agents/skills/` (above), or `.windsurf/skills/` in a project |

## Cline

Cline reads skills from its own directory:

```sh
mkdir -p ~/.cline/skills/quillgo
curl -fsSL https://raw.githubusercontent.com/arttttx/quillgo/main/skills/quillgo/SKILL.md \
  -o ~/.cline/skills/quillgo/SKILL.md
```

## Rules instead of skills

A skill is loaded when the agent decides it is relevant. A rule scoped to `**/*.qgo` is attached every time a `.qgo` file is in context. Use one if your tool supports it and you want the guidance always on. Each file below contains the same text as the skill, with the frontmatter the tool expects:

| Tool | File | Put it at |
|---|---|---|
| Cursor | [`cursor/quillgo.mdc`](cursor/quillgo.mdc) | `.cursor/rules/quillgo.mdc` |
| GitHub Copilot | [`copilot/quillgo.instructions.md`](copilot/quillgo.instructions.md) | `.github/instructions/quillgo.instructions.md` |
| Windsurf | [`windsurf/quillgo.md`](windsurf/quillgo.md) | `.windsurf/rules/quillgo.md` |
| Cline | [`cline/quillgo.md`](cline/quillgo.md) | `.clinerules/quillgo.md` |
| Kiro | [`kiro/quillgo.md`](kiro/quillgo.md) | `.kiro/steering/quillgo.md` |
| Anything that reads `AGENTS.md`, `GEMINI.md`, Aider's `CONVENTIONS.md`, Zed's `.rules` | [`agents-md/quillgo.md`](agents-md/quillgo.md) | append it to that file |

For example, for Cursor in the current project:

```sh
mkdir -p .cursor/rules
curl -fsSL https://raw.githubusercontent.com/arttttx/quillgo/main/integrations/cursor/quillgo.mdc \
  -o .cursor/rules/quillgo.mdc
```

Rules match only `.qgo` files. `.go` files with `//go:build qgo` are not covered by the glob. The skill covers them.

## Maintaining

Edit only `skills/quillgo/SKILL.md`, then run `integrations/generate.sh`. `integrations/generate.sh -check` fails when a generated file is stale, and the `go test` suite runs it.
