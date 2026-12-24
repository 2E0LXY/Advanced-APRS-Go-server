#!/usr/bin/env bash
# Publishes one firmware's build.
#
#   publish-firmware.sh tracker|igate X.Y.Z DIR
#
# DIR holds the .bin images. Needs GH_TOKEN, GITHUB_REPOSITORY and GITHUB_SHA.
#
# 1. <kind>-vX.Y.Z: a release that is never changed once published.
# 2. firmware-latest: the rolling release that devices and the web flasher
#    read. Only this kind's assets are replaced, images before the version
#    file.
#
# Neither is ever marked "latest": that is the server's own release.
set -euo pipefail

kind=$1
version=$2
dir=$3
repo=$GITHUB_REPOSITORY
tag="$kind-v$version"
rolling=firmware-latest
manifest="$kind-version.json"

case "$kind" in
  tracker) expected=2 pattern='^2E0LXY-TDeck-Plus-.*\.bin$' title="LoRa APRS Tracker $version" ;;
  igate)   expected=6 pattern='^2E0LXY-(Heltec|LilyGO)-.*\.bin$' title="LoRa APRS iGate $version" ;;
  *) echo "unknown firmware: $kind" >&2; exit 1 ;;
esac
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "version must be X.Y.Z: $version" >&2; exit 1; }

check_images() {
  local files=("$dir"/*.bin) f
  [ "${#files[@]}" -eq "$expected" ] || { echo "expected $expected images in $dir, found: ${files[*]}" >&2; exit 1; }
  for f in "${files[@]}"; do
    [[ "$(basename "$f")" =~ $pattern ]] && [ -s "$f" ] || { echo "unexpected or empty image: $f" >&2; exit 1; }
  done
}
check_images

# Temporary files; the runner is discarded after the job.
work=$(mktemp -d)

draft=$(gh release view "$tag" --repo "$repo" --json isDraft --jq .isDraft 2>/dev/null || echo none)
if [ "$draft" = false ]; then
  # A re-run: publish what was released, not this fresh build.
  echo "$tag already exists; using its images"
  dir="$work/released"
  mkdir "$dir"
  gh release download "$tag" --repo "$repo" --pattern '*.bin' --dir "$dir"
  check_images
else
  # A draft is left over from a failed run.
  if [ "$draft" = true ]; then gh release delete "$tag" --repo "$repo" --yes; fi
  gh release create "$tag" "$dir"/*.bin --repo "$repo" --verify-tag --latest=false \
    --title "$title" \
    --notes "Firmware built from firmware/$kind. For the newest images see the $rolling release."
fi

if ! gh release view "$rolling" --repo "$repo" >/dev/null 2>&1; then
  gh release create "$rolling" --repo "$repo" --target "$GITHUB_SHA" --latest=false --prerelease \
    --title "Current firmware" \
    --notes "Current LoRa APRS tracker and iGate images, replaced by each firmware release. Devices and the aprsnet.uk web flasher download from here."
fi

assets=$(gh release view "$rolling" --repo "$repo" --json assets --jq '.assets[].name')

# Never move the rolling release backwards, for example when an old tag is re-run.
if grep -Fxq "$manifest" <<<"$assets"; then
  gh release download "$rolling" --repo "$repo" --pattern "$manifest" --dir "$work"
  current=$(jq -r .version "$work/$manifest")
  if [ "$current" != "$version" ] && [ "$(printf '%s\n%s\n' "$current" "$version" | sort -V | tail -1)" = "$current" ]; then
    echo "::notice::$rolling already holds $kind $current; leaving it"
    exit 0
  fi
fi

# A signature of the file being replaced must not outlive it.
remove_signature() {
  if grep -Fxq "$1.minisig" <<<"$assets"; then
    gh release delete-asset "$rolling" "$1.minisig" --repo "$repo" --yes
  fi
}

entries='{}'
for f in "$dir"/*.bin; do
  name=$(basename "$f")
  remove_signature "$name"
  entries=$(jq -c --arg n "$name" --argjson s "$(stat -c %s "$f")" \
    --arg h "$(sha256sum "$f" | cut -d' ' -f1)" '.[$n] = {size: $s, sha256: $h}' <<<"$entries")
done
gh release upload "$rolling" "$dir"/*.bin --repo "$repo" --clobber

jq -n --arg v "$version" --argjson f "$entries" '{version: $v, files: $f}' > "$work/$manifest"
remove_signature "$manifest"
gh release upload "$rolling" "$work/$manifest" --repo "$repo" --clobber
