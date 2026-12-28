#!/usr/bin/env bash
# Sign Zaparoo Core for macOS and package the release assets.
#
# Usage:
#   scripts/mac/sign.sh <adhoc|developer-id> <app> <arm64-binary> <amd64-binary> <version> <out-dir>
#
# <app> is the bundle from scripts/mac/assemble.sh and is signed in place. The
# per-arch binaries are copied, not changed. <out-dir> receives:
#   zaparoo-mac_arm64-<version>.zip      signed CLI, makezip layout
#   zaparoo-mac_amd64-<version>.zip      signed CLI, makezip layout
#   zaparoo-macapp_universal-<version>.zip  the app, top level "Zaparoo Core.app/"
#   Zaparoo-Core-<version>.dmg
#
# adhoc signs with no identity and skips notarization, for test builds and
# local checks. developer-id signs with a Developer ID Application identity,
# notarizes the app, the CLI binaries and the disk image, and staples the app
# and the disk image. It reads:
#   IDENTITY             codesign identity, such as
#                        "Developer ID Application: Example Pty Ltd (TEAMID)"
#   KEYCHAIN             optional keychain holding the identity
#   APPLE_API_KEY_PATH   App Store Connect API key (.p8) for notarytool
#   APPLE_API_KEY_ID     its key ID
#   APPLE_API_ISSUER_ID  its issuer ID
set -euo pipefail

if [[ $# -ne 6 ]]; then
	echo "usage: $0 <adhoc|developer-id> <app> <arm64-binary> <amd64-binary> <version> <out-dir>" >&2
	exit 2
fi

mode=$1
app=$2
arm64_bin=$3
amd64_bin=$4
version=$5
mkdir -p "$6"
out=$(cd "$6" && pwd)
root=$(cd "$(dirname "$0")/../.." && pwd)

case "$mode" in
adhoc) ;;
developer-id)
	for var in IDENTITY APPLE_API_KEY_PATH APPLE_API_KEY_ID APPLE_API_ISSUER_ID; do
		if [[ -z "${!var:-}" ]]; then
			echo "error: $var is required for developer-id signing" >&2
			exit 1
		fi
	done
	;;
*)
	echo "error: mode must be adhoc or developer-id, not $mode" >&2
	exit 2
	;;
esac

for path in "$app/Contents/Info.plist" "$arm64_bin" "$amd64_bin"; do
	if [[ ! -f "$path" ]]; then
		echo "error: $path does not exist" >&2
		exit 1
	fi
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# sign signs code with the runtime hardening notarization requires. macOS
# ships bash 3.2, where an empty array trips set -u, hence no optional arrays.
sign() {
	if [[ "$mode" == adhoc ]]; then
		codesign --force --options runtime --sign - --timestamp=none "$@"
	else
		retry codesign --force --options runtime --sign "$IDENTITY" --timestamp \
			${KEYCHAIN:+--keychain "$KEYCHAIN"} "$@"
	fi
}

submit_for_notarization() {
	xcrun notarytool submit "$1" \
		--key "$APPLE_API_KEY_PATH" \
		--key-id "$APPLE_API_KEY_ID" \
		--issuer "$APPLE_API_ISSUER_ID" \
		--wait \
		--output-format json >"$2"
}

# retry runs a command that talks to Apple up to four times. A release build
# cannot be re-run, so one failed request would mean starting it over.
retry() {
	local attempt
	for attempt in 1 2 3; do
		"$@" && return 0
		echo "attempt $attempt failed, trying again: $1" >&2
		sleep $((attempt * 15))
	done
	"$@"
}

notarize() {
	local file=$1 result="$work/notary.json" status id
	if ! retry submit_for_notarization "$file" "$result"; then
		cat "$result" >&2 || true
		echo "error: notarization submission failed for $file" >&2
		exit 1
	fi
	status=$(plutil -extract status raw -o - "$result")
	id=$(plutil -extract id raw -o - "$result")
	echo "notarization of $(basename "$file"): $status ($id)"
	if [[ "$status" != Accepted ]]; then
		xcrun notarytool log "$id" \
			--key "$APPLE_API_KEY_PATH" \
			--key-id "$APPLE_API_KEY_ID" \
			--issuer "$APPLE_API_ISSUER_ID" >&2 || true
		exit 1
	fi
}

# The CLI binaries. A bare Mach-O cannot hold a stapled ticket, so they are
# notarized through a zip and Gatekeeper looks the ticket up online.
for arch in arm64 amd64; do
	src_var="${arch}_bin"
	dir="$work/cli/mac_$arch"
	mkdir -p "$dir"
	cp "${!src_var}" "$dir/zaparoo"
	chmod 755 "$dir/zaparoo"
	sign --identifier org.zaparoo.core.cli "$dir/zaparoo"
	codesign --verify --strict --verbose=2 "$dir/zaparoo"
done
if [[ "$mode" == developer-id ]]; then
	ditto -c -k --keepParent "$work/cli" "$work/cli.zip"
	notarize "$work/cli.zip"
fi
for arch in arm64 amd64; do
	name="zaparoo-mac_${arch}-${version}.zip"
	(cd "$root" && go run ./scripts/tasks/utils/makezip mac "$work/cli/mac_$arch" zaparoo "$name")
	mv "$work/cli/mac_$arch/$name" "$out/$name"
done

# The app. Its only code is the main executable, which signing the bundle
# covers, so there is nothing further inside to sign first.
sign "$app"
codesign --verify --deep --strict --verbose=2 "$app"
if [[ "$mode" == developer-id ]]; then
	ditto -c -k --keepParent "$app" "$work/app.zip"
	notarize "$work/app.zip"
	retry xcrun stapler staple "$app"
	xcrun stapler validate "$app"
	spctl --assess --type execute --verbose=2 "$app"
fi
app_zip="$out/zaparoo-macapp_universal-${version}.zip"
rm -f "$app_zip"
ditto -c -k --keepParent "$app" "$app_zip"

# The disk image: the app beside a link to /Applications to drag it onto.
dmg="$out/Zaparoo-Core-${version}.dmg"
mkdir -p "$work/dmg"
ditto "$app" "$work/dmg/$(basename "$app")"
ln -s /Applications "$work/dmg/Applications"
rm -f "$dmg"
hdiutil create -volname "Zaparoo Core" -srcfolder "$work/dmg" -fs HFS+ -format UDZO -ov "$dmg"
if [[ "$mode" == adhoc ]]; then
	codesign --force --sign - --timestamp=none "$dmg"
else
	codesign --force --sign "$IDENTITY" --timestamp ${KEYCHAIN:+--keychain "$KEYCHAIN"} "$dmg"
	notarize "$dmg"
	retry xcrun stapler staple "$dmg"
	xcrun stapler validate "$dmg"
	spctl --assess --type open --context context:primary-signature --verbose=2 "$dmg"
fi
codesign --verify --strict --verbose=2 "$dmg"

echo "signed ($mode):"
ls -l "$out/zaparoo-mac_arm64-${version}.zip" "$out/zaparoo-mac_amd64-${version}.zip" "$app_zip" "$dmg"
