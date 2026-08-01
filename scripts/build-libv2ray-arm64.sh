#!/usr/bin/env bash
# Rebuild the arm64 Android library with the pinned Xray patches.
set -euo pipefail

readonly ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly BUILD_DIR="$ROOT_DIR/.build"
readonly XRAY_DIR="$BUILD_DIR/xray-core"
readonly MODULE_DIR="$BUILD_DIR/androidlib"
readonly HTTP_PATCH_FILE="$ROOT_DIR/patches/xray-core-http-connect-custom-host.patch"
readonly CMCC_SOCKS_PATCH_FILE="$ROOT_DIR/patches/xray-core-cmcc-private-socks.patch"
readonly XRAY_REPOSITORY="https://github.com/autorepobot/xray-core.git"
readonly XRAY_COMMIT="5ca6f4b7d4dc20a881d4330e498892697627ec0c"
readonly GEOIP_ONLY_CN_PRIVATE="geoip-only-cn-private.dat"
readonly GEOIP_ONLY_CN_PRIVATE_URL="https://raw.githubusercontent.com/Loyalsoldier/geoip/release/$GEOIP_ONLY_CN_PRIVATE"
# The app build uses the default sibling path; standalone CI can override it.
readonly OUTPUT_AAR="${OUTPUT_AAR:-$ROOT_DIR/../V2rayNG/app/libs/libv2ray.aar}"
readonly STAGED_AAR="$BUILD_DIR/libv2ray-arm64.aar"

command -v git >/dev/null
command -v go >/dev/null
if ! command -v gomobile >/dev/null; then
    GO_BIN="$(go env GOBIN)"
    if [[ -z "$GO_BIN" ]]; then
        GO_BIN="$(go env GOPATH)/bin"
    fi
    if [[ -x "$GO_BIN/gomobile" ]]; then
        export PATH="$GO_BIN:$PATH"
    fi
fi
command -v gomobile >/dev/null

if [[ -z "${ANDROID_HOME:-}" && -n "${ANDROID_SDK_ROOT:-}" ]]; then
    export ANDROID_HOME="$ANDROID_SDK_ROOT"
fi
: "${ANDROID_HOME:?Set ANDROID_HOME or ANDROID_SDK_ROOT to the Android SDK.}"
if [[ -z "${ANDROID_NDK_HOME:-}" ]]; then
    export ANDROID_NDK_HOME="$ANDROID_HOME/ndk/29.0.14206865"
fi
if [[ ! -d "$ANDROID_NDK_HOME" ]]; then
    printf 'Android NDK not found: %s\n' "$ANDROID_NDK_HOME" >&2
    exit 1
fi

mkdir -p "$BUILD_DIR"
if [[ ! -d "$XRAY_DIR/.git" ]]; then
    rm -rf "$XRAY_DIR"
    git clone "$XRAY_REPOSITORY" "$XRAY_DIR"
fi

git -C "$XRAY_DIR" fetch --force --tags origin
git -C "$XRAY_DIR" checkout --detach "$XRAY_COMMIT"
git -C "$XRAY_DIR" reset --hard "$XRAY_COMMIT"
git -C "$XRAY_DIR" clean -fdx
for patch_file in "$HTTP_PATCH_FILE" "$CMCC_SOCKS_PATCH_FILE"; do
    git -C "$XRAY_DIR" apply --unidiff-zero --check "$patch_file"
    git -C "$XRAY_DIR" apply --unidiff-zero "$patch_file"
done

(
    cd "$XRAY_DIR"
    GOWORK=off go test ./proxy/http ./proxy/socks
    GOWORK=off go test ./infra/conf -run '^TestSocks'
)

rm -rf "$MODULE_DIR"
mkdir -p "$MODULE_DIR"
if [[ ! -s "$ROOT_DIR/assets/$GEOIP_ONLY_CN_PRIVATE" ]]; then
    command -v curl >/dev/null
    curl -fsSL --retry 3 --connect-timeout 15 "$GEOIP_ONLY_CN_PRIVATE_URL" \
        -o "$ROOT_DIR/assets/$GEOIP_ONLY_CN_PRIVATE"
fi
for asset in geoip.dat geosite.dat "$GEOIP_ONLY_CN_PRIVATE"; do
    test -s "$ROOT_DIR/assets/$asset"
done
cp "$ROOT_DIR"/go.mod "$ROOT_DIR"/go.sum "$ROOT_DIR"/libv2ray_*.go "$MODULE_DIR/"
cp -a "$ROOT_DIR/assets" "$MODULE_DIR/assets"
(
    cd "$MODULE_DIR"
    GOWORK=off go mod edit -replace=github.com/xtls/xray-core="$XRAY_DIR"
    GOWORK=off go test .
)

gomobile init
(
    cd "$MODULE_DIR"
    GOWORK=off gomobile bind \
        -target=android/arm64 \
        -androidapi 24 \
        -trimpath \
        -ldflags='-s -w -buildid= -checklinkname=0' \
        -o "$STAGED_AAR" \
        ./
)

test -s "$STAGED_AAR"
mkdir -p "$(dirname "$OUTPUT_AAR")"
install -m 0644 "$STAGED_AAR" "$OUTPUT_AAR"
printf 'Built %s from Xray-core %s\n' "$OUTPUT_AAR" "$XRAY_COMMIT"
