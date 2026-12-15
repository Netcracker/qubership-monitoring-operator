#!/usr/bin/env bash
# Sets the chart version, the appVersion, and the default tags of the project images in _images.tpl.
# Usage: set-chart-versions.sh <Chart.yaml> <chart version> <appVersion>
set -euo pipefail

chart=$1 version=$2 app_version=$3
images_tpl="$(dirname "$chart")/templates/_images.tpl"
semver='^[0-9]+\.[0-9]+\.[0-9]+$'

[[ "$version" =~ $semver ]] || {
    echo "::error::Chart version must be MAJOR.MINOR.PATCH, got '${version}'"
    exit 1
}
[[ "$app_version" =~ $semver ]] || {
    echo "::error::appVersion must be MAJOR.MINOR.PATCH, got '${app_version}'"
    exit 1
}

sed -i -E "s/^version:.*/version: ${version}/; s/^appVersion:.*/appVersion: ${app_version}/" "$chart"
grep -Fxq "version: ${version}" "$chart" || {
    echo "::error::Failed to set version in ${chart}"
    exit 1
}
grep -Fxq "appVersion: ${app_version}" "$chart" || {
    echo "::error::Failed to set appVersion in ${chart}"
    exit 1
}

# The external test pipeline rewrites these literal references, so they stay plain strings
sed -i -E "s#(ghcr\.io/netcracker/qubership-(monitoring-operator|monitoring-int-tests|etcd-certs-to-secret)):[a-zA-Z0-9._-]+#\1:${app_version}#" "$images_tpl"
pinned=$(grep -cE "ghcr\.io/netcracker/qubership-(monitoring-operator|monitoring-int-tests|etcd-certs-to-secret):${app_version//./\\.}\"" "$images_tpl" || true)
[ "$pinned" -eq 3 ] || {
    echo "::error::Expected 3 default images pinned to ${app_version} in ${images_tpl}, found ${pinned}"
    exit 1
}
