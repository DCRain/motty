#!/bin/bash
# Build the Motty installer using the already-built Motty.app.
set -euo pipefail
if [ "$#" -ne 4 ]; then
    echo "Usage: $0 Motty.app amd64|arm64 version output.pkg" >&2
    exit 2
fi
app=$1 arch=$2 version=$3 out=$4
case "$arch" in amd64|arm64) ;; *) echo "Unsupported architecture: $arch" >&2; exit 2 ;; esac
script_dir=$(cd "$(dirname "$0")" && pwd)
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
root=$stage/root
helper=$root/Library/PrivilegedHelperTools/dev.motty.tailscale
mkdir -p "$root/Applications" "$helper" "$stage/scripts"
ditto "$app" "$root/Applications/Motty.app"

# The Go checksum database verifies the pinned upstream module. Build in a
# private module directory so packaging never changes Motty's dependencies.
tailscale_version=v1.106.6
mkdir "$stage/tailscale"
(
    cd "$stage/tailscale"
    export GOWORK=off GOOS=darwin GOARCH="$arch" CGO_ENABLED=0
    go mod init motty.local/tailscale-package
    go get "tailscale.com/cmd/tailscale@$tailscale_version" "tailscale.com/cmd/tailscaled@$tailscale_version"
    short_version=${tailscale_version#v}
    ldflags="-s -w -X tailscale.com/version.shortStamp=$short_version -X tailscale.com/version.longStamp=$short_version-motty"
    for program in tailscale tailscaled; do
        go build -trimpath -ldflags="$ldflags" -o "$helper/$program" "tailscale.com/cmd/$program"
        codesign --force --sign "${APPLE_SIGNING_IDENTITY:--}" "$helper/$program"
    done
    module=$(go list -m -f '{{.Dir}}' tailscale.com)
    cp "$module/LICENSE" "$helper/LICENSE"
)
tr -d '\r' <"$script_dir/job.plist" >"$helper/job.plist"
plutil -lint "$helper/job.plist"
tr -d '\r' <"$script_dir/postinstall" >"$stage/scripts/postinstall"
chmod 0755 "$stage/scripts/postinstall"
set --
if [ -n "${APPLE_INSTALLER_SIGNING_IDENTITY:-}" ]; then
    set -- --sign "$APPLE_INSTALLER_SIGNING_IDENTITY"
fi
pkgbuild --root "$root" --scripts "$stage/scripts" --install-location / \
    --ownership recommended --identifier dev.motty.app.installer --version "$version" \
    "$@" "$out"
