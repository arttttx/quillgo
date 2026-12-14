#!/bin/sh
# Generates rule files for AI tools that use rules rather than skills.
# The source is skills/quillgo/SKILL.md.
#   integrations/generate.sh          regenerate
#   integrations/generate.sh -check   exit 1 if any file is stale
set -eu
cd "$(dirname "$0")"
src=../skills/quillgo/SKILL.md
desc='QuillGo (.qgo) dialect: Go plus the ? error-propagation operator'
body() { awk 'NR==1 && /^---$/ {fm=1; next} fm && /^---$/ {fm=0; next} !fm' "$src" | sed '1{/^$/d;}'; }

out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
mkdir -p "$out/cursor" "$out/copilot" "$out/windsurf" "$out/cline" "$out/kiro" "$out/agents-md"
note='<!-- Generated from skills/quillgo/SKILL.md by integrations/generate.sh. Do not edit. -->'

{ printf -- '---\ndescription: "%s"\nglobs: "**/*.qgo"\nalwaysApply: false\n---\n%s\n\n' "$desc" "$note"; body; } > "$out/cursor/quillgo.mdc"
{ printf -- '---\napplyTo: "**/*.qgo"\n---\n%s\n\n' "$note"; body; } > "$out/copilot/quillgo.instructions.md"
{ printf -- '---\ntrigger: glob\nglobs: "**/*.qgo"\n---\n%s\n\n' "$note"; body; } > "$out/windsurf/quillgo.md"
{ printf -- '---\npaths:\n  - "**/*.qgo"\n---\n%s\n\n' "$note"; body; } > "$out/cline/quillgo.md"
{ printf -- '---\ninclusion: fileMatch\nfileMatchPattern: "**/*.qgo"\n---\n%s\n\n' "$note"; body; } > "$out/kiro/quillgo.md"
{ printf -- '%s\n\n' "$note"; body; } > "$out/agents-md/quillgo.md"

if [ "${1:-}" = -check ]; then
	for f in $(cd "$out" && find . -type f); do
		cmp -s "$out/$f" "$f" || { echo "stale: integrations/${f#./} (run integrations/generate.sh)" >&2; exit 1; }
	done
	exit 0
fi
for f in $(cd "$out" && find . -type f); do
	mkdir -p "$(dirname "$f")"
	cp "$out/$f" "$f"
done
