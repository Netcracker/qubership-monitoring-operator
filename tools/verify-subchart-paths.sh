#!/usr/bin/env bash

set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repository_root="$(cd "${script_dir}/.." && pwd)"
chart_root="charts/qubership-monitoring-operator/charts"
failures=0

renames=(
    "blackbox-exporter:blackboxExporter"
    "cert-exporter:certExporter"
    "cloud-events-exporter:cloudEventsExporter"
    "cloudwatch-exporter:cloudwatchExporter"
    "common-dashboards:commonDashboards"
    "goldpinger-exporter:goldpingerExporter"
    "grafana-operator:grafana"
    "graphite-remote-adapter:graphite_remote_adapter"
    "json-exporter:jsonExporter"
    "network-latency-exporter:networkLatencyExporter"
    "prometheus-operator:prometheus"
    "prometheus-adapter-operator:prometheusAdapter"
    "promitor-agent-resource-discovery:promitorAgentResourceDiscovery"
    "promitor-agent-scraper:promitorAgentScraper"
    "ssl-exporter:sslExporter"
    "stackdriver-exporter:stackdriverExporter"
    "version-exporter:versionExporter"
    "victoriametrics-operator:victoriametrics"
)

cd "${repository_root}"

for rename in "${renames[@]}"; do
    old_name="${rename%%:*}"
    new_name="${rename#*:}"
    old_directory="${chart_root}/${old_name}"
    new_directory="${chart_root}/${new_name}"

    if [[ -e "${old_directory}" ]]; then
        echo "The obsolete subchart directory still exists: ${old_directory}" >&2
        failures=1
    fi

    if [[ ! -d "${new_directory}" ]]; then
        echo "The renamed subchart directory is missing: ${new_directory}" >&2
        failures=1
    fi

    # A standalone component can have its own charts/<name> directory.
    # Only the operator's fully qualified path is obsolete in those files.
    paths=(. ':(exclude)tools/verify-subchart-paths.sh')
    standalone_paths=()
    if [[ -f "components/${old_name}/charts/${old_name}/Chart.yaml" ]]; then
        standalone_paths=("components/${old_name}/" .github/docker-release-config.json tools/test_ci_changes.py)
        for path in "${standalone_paths[@]}"; do
            paths+=(":(exclude)$path")
        done
    fi
    stale_references="$(
        git grep -n -F "charts/${old_name}" -- "${paths[@]}" || true
        if [[ ${#standalone_paths[@]} -gt 0 ]]; then
            git grep -n -F "${old_directory}" -- "${standalone_paths[@]}" || true
        fi
    )"
    if [[ -n "${stale_references}" ]]; then
        echo "Replace stale subchart path references from ${old_name} to ${new_name}:" >&2
        printf '%s\n' "${stale_references}" >&2
        failures=1
    fi
done

if [[ "${failures}" -ne 0 ]]; then
    exit 1
fi

echo "Subchart directory names and repository references are consistent."
