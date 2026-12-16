#!/bin/sh
set -eu

image=${1:?expected a DMG path}
hdiutil verify -quiet "$image"
work=$(mktemp -d)
volume="$work/volume"
mounted=no
cleanup() {
    if [ "$mounted" = yes ]; then
        hdiutil detach -quiet "$volume" || return 1
    fi
    rm -rf "$work"
}
trap cleanup EXIT
mkdir "$volume"
hdiutil attach -quiet -readonly -nobrowse -mountpoint "$volume" "$image"
mounted=yes

for entry in "$volume"/*; do
    case "${entry##*/}" in
        "Feilian Proxy.app"|Applications) ;;
        *) echo "Unexpected DMG item: ${entry##*/}" >&2; exit 1 ;;
    esac
done
if [ "$(readlink "$volume/Applications")" != /Applications ]; then
    echo 'DMG must contain an Applications link pointing to /Applications' >&2
    exit 1
fi

# Simulate copying out of the read-only image without touching /Applications.
app="$work/Feilian Proxy.app"
ditto "$volume/Feilian Proxy.app" "$app"
test -x "$app/Contents/MacOS/feilian-proxy"
codesign --verify --strict "$app"
echo 'DMG verified: only the signed app and Applications link are visible'
