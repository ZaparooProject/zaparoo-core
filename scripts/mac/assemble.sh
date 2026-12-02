#!/usr/bin/env bash
# Assemble "Zaparoo Core.app" from a universal zaparoo binary.
#
# Usage: scripts/mac/assemble.sh <universal-binary> <version> <out-dir>
#
# Writes <out-dir>/Zaparoo Core.app, replacing any bundle already there. The
# bundle is unsigned; scripts/mac/sign.sh signs it.
set -euo pipefail

if [[ $# -ne 3 ]]; then
	echo "usage: $0 <universal-binary> <version> <out-dir>" >&2
	exit 2
fi

bin=$1
version=$2
mkdir -p "$3"
out=$(cd "$3" && pwd)
root=$(cd "$(dirname "$0")/../.." && pwd)
app="$out/Zaparoo Core.app"

if [[ ! -f "$bin" ]]; then
	echo "error: $bin does not exist" >&2
	exit 1
fi

rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp "$bin" "$app/Contents/MacOS/Zaparoo Core"
chmod 755 "$app/Contents/MacOS/Zaparoo Core"
cp "$root/cmd/mac/app/icon.icns" "$app/Contents/Resources/icon.icns"
printf 'APPL????' >"$app/Contents/PkgInfo"
(cd "$root" && go run ./scripts/tasks/utils/macmeta \
	-version "$version" \
	-template cmd/mac/app/Info.plist.tmpl \
	-out "$app/Contents/Info.plist")

echo "assembled $app"
