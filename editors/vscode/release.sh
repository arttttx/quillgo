#!/bin/sh
# Publishes the extension version from package.json as a GitHub release
# vscode-v<version> with the asset quillgo-<version>.vsix.
# The site and README link to the latest release.
set -eu
cd "$(dirname "$0")"
ver=$(node -p 'require("./package.json").version')
tag="vscode-v$ver"
vsix="quillgo-$ver.vsix"
if gh release view "$tag" >/dev/null 2>&1; then
	echo "$tag already released; bump version in package.json" >&2
	exit 1
fi
npm ci --silent
npm run --silent check
npx --yes @vscode/vsce@3 package --no-dependencies -o "$vsix"
gh release create "$tag" "$vsix" --latest \
	--title "QuillGo for VS Code $ver" \
	--notes "Install: \`code --install-extension $vsix\` (also Cursor, VSCodium). Requires \`qgo\` and \`gopls\` on PATH, see README."
rm -f "$vsix"
