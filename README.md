# Qubership Monitoring Operator

[![Build](https://github.com/Netcracker/qubership-monitoring-operator/actions/workflows/build.yaml/badge.svg)](https://github.com/Netcracker/qubership-monitoring-operator/actions/workflows/build.yaml)
[![Check Links](https://github.com/Netcracker/qubership-monitoring-operator/actions/workflows/link-checker.yaml/badge.svg)](https://github.com/Netcracker/qubership-monitoring-operator/actions/workflows/link-checker.yaml)
[![Super-Linter](https://github.com/Netcracker/qubership-monitoring-operator/actions/workflows/super-linter.yaml/badge.svg)](https://github.com/Netcracker/qubership-monitoring-operator/actions/workflows/super-linter.yaml)
[![Go Report Card](https://goreportcard.com/badge/github.com/Netcracker/qubership-monitoring-operator)](https://goreportcard.com/report/github.com/Netcracker/qubership-monitoring-operator)
[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)

A comprehensive Kubernetes operator that simplifies the deployment and management of production-ready monitoring stacks.
Built to handle complex monitoring environments with minimal operational overhead while providing maximum
flexibility and scalability.

## What is Qubership Monitoring Operator?

The Qubership Monitoring Operator is a cloud-native solution that automates the deployment and management of complete
monitoring infrastructure on Kubernetes. It orchestrates industry-standard monitoring tools and provides a unified
interface for comprehensive observability.

### Key Benefits

- **Automated Management**: Deploy and manage complex monitoring stacks with a single custom resource
- **Production Ready**: Battle-tested configurations optimized for enterprise environments
- **Multi-Stack Support**: Choose between VictoriaMetrics or Prometheus based on your needs
- **Resource Efficient**: VictoriaMetrics uses 2-5x less RAM compared to Prometheus
- **Cloud Native**: Seamless integration with AWS, Azure, and Google Cloud platforms
- **Complete Observability**: Metrics collection, visualization, alerting, and autoscaling in one package
- **Zero Downtime**: Rolling updates and high availability configurations out of the box

## What You Get

### Core Components

- **Time Series Database**: VictoriaMetrics or Prometheus for metrics storage
- **Visualization**: Grafana with pre-built dashboards for Kubernetes and applications
- **Alerting**: AlertManager or VMAlert for intelligent alert management
- **Metrics Collection**: Automated discovery and scraping of application metrics
- **Autoscaling**: Horizontal Pod Autoscaler integration with custom metrics

### Included Exporters

- **Infrastructure**: node-exporter, kube-state-metrics for Kubernetes insights
- **Security**: cert-exporter for TLS certificate monitoring
- **Network**: blackbox-exporter for endpoint monitoring and network latency tracking
- **Cloud Platforms**: AWS CloudWatch, Azure Monitor, Google Cloud Operations exporters
- **Custom**: JSON exporter for REST APIs, version exporter for application versioning
- **Events**: cloud-events-exporter for CloudEvents monitoring

### Integrations

- **Graphite**: graphite-remote-adapter for Graphite integration
- **Load Balancing**: promxy for high availability and federation
- **Model Context Protocol**: optional Grafana and VictoriaMetrics MCP servers for querying and troubleshooting the
  monitoring stack from MCP-compatible AI agents

## Architecture

```mermaid
graph TB
    subgraph "Deployment & Management"
        HELM[Helm Chart]
        MO[Monitoring Operator]
        PM[PlatformMonitoring CR]
    end

    subgraph "Core Monitoring Stack"
        VM[VictoriaMetrics OR Prometheus Stack]
        GRAF[Grafana]
        AM[AlertManager]
    end

    subgraph "Metrics Sources"
        CLOUDS[Public Clouds<br/>AWS CloudWatch, Azure Monitor, Google Cloud Operations]
        LOCAL[Local Metrics<br/>Kubernetes, Infrastructure, Network, Applications]
    end

    subgraph "External Integrations"
        NOTIF[Notifications<br/>Slack, Email, PagerDuty]
    end

    %% Deployment flow
    HELM -->|deploys| MO
    MO -->|watches| PM
    PM -->|configures| VM
    PM -->|configures| GRAF
    PM -->|configures| AM

    %% Data flow
    CLOUDS -->|metrics| VM
    LOCAL -->|metrics| VM

    %% Visualization & Alerting
    GRAF -->|queries| VM
    AM -->|alerts from| VM
    AM -->|sends| NOTIF

    %% Styling
    classDef management fill:#e3f2fd,stroke:#1976d2,stroke-width:2px
    classDef core fill:#f3e5f5,stroke:#7b1fa2,stroke-width:2px
    classDef sources fill:#e8f5e8,stroke:#388e3c,stroke-width:2px
    classDef external fill:#fff3e0,stroke:#f57c00,stroke-width:2px

    class HELM,MO,PM management
    class VM,GRAF,AM core
    class CLOUDS,LOCAL sources
    class NOTIF external
```

## Quick Start

### Prerequisites

- Kubernetes 1.25+ or OpenShift 4.12+ cluster
- Helm 3.0+
- kubectl configured for your cluster

### 1. Install or upgrade required CRDs

Before upgrading from Prometheus Operator 0.93 to 0.94, check existing `ScrapeConfig` resources and update values that
the new CRD rejects. Follow the
[ScrapeConfig migration steps](docs/user-guides/manual-create-crds.md#prometheus-operator-094-scrapeconfig-upgrade)
before applying the CRDs.

**Install from source:**

Choose a published tag from [GitHub Releases](https://github.com/Netcracker/qubership-monitoring-operator/releases)
and use it for both charts. To deploy a development checkout, see
[Deploying images built from source](#deploying-images-built-from-source) for the image overrides.

```bash
# Replace vX.Y.Z with the published release tag
git clone --branch vX.Y.Z https://github.com/Netcracker/qubership-monitoring-operator.git

cd qubership-monitoring-operator

# Run this before installing or upgrading the operator. Server-side apply creates new CRDs, updates existing CRDs, and
# avoids the last-applied-configuration annotation size limit.
kubectl apply --server-side --force-conflicts -f charts/qubership-monitoring-crds/crds/
```

Ordinary `helm upgrade` does not upgrade CRDs. Alternatively, an Argo CD Application pointed to the CRD Helm chart
can apply the complete CRD set. Before transferring existing Helm-managed CRDs to Argo CD, run the one-time
`kubectl apply --server-side --force-conflicts` command above so Argo CD does not encounter field-ownership conflicts.
Choose a tag from [GitHub Releases](https://github.com/Netcracker/qubership-monitoring-operator/releases).
Replace `vX.Y.Z` in both Applications' `source.targetRevision` fields with that tag.

Example CRD Application spec:

```yaml
project: default
source:
  repoURL: https://github.com/Netcracker/qubership-monitoring-operator
  path: charts/qubership-monitoring-crds
  targetRevision: refs/tags/vX.Y.Z
destination:
  server: https://kubernetes.default.svc
  namespace: monitoring
syncPolicy:
  automated:
    prune: true
    selfHeal: true
    enabled: true
  syncOptions:
    - CreateNamespace=true
    - ApplyOutOfSyncOnly=true
    - ServerSideApply=true
ignoreDifferences:
  - group: apiextensions.k8s.io
    kind: CustomResourceDefinition
    jsonPointers:
      - /spec/preserveUnknownFields
```

With `ServerSideApply=true`, Argo CD applies CRDs in the same manner as the `kubectl apply --server-side` command
above. When the operator chart is deployed as a separate Application, set `source.helm.skipCrds: true` so that the CRD
and operator Applications do not compete for CRD ownership.

The Grafana Operator v4-to-v5 upgrade does not preserve every existing configuration behavior. Before upgrading,
review the [Grafana v5 upgrade limitations](docs/user-guides/grafana-v5-upgrade.md) and confirm that the existing
`PlatformMonitoring` configuration uses the supported profile.

When upgrading from a release that contains Grafana Operator v4 CRDs, including `v0.88.0`, use `v0.89.0` or a later
published release. Set both Applications to the same target tag and stage the upgrade without pruning. For `v0.89.0`,
apply the [release image overrides](docs/installation/deploy.md#pinning-release-images) in the operator Application.

1. Disable automated sync and pruning for both the CRD and operator Applications. Wait for any in-progress sync to
   finish before starting the upgrade.
2. Update and manually sync the CRD Application without pruning. This installs the v5 CRDs while retaining the v4
   Grafana and GrafanaDataSource CRDs needed as migration inputs.
3. Set `source.helm.skipCrds: true` on the operator Application, update it to the same release tag, and manually sync
   it without pruning.
4. Wait for `PlatformMonitoring` to report `Successful=True`, the v5 Grafana resource to become ready, and every v5
   GrafanaDatasource to report successful synchronization. Verify any datasource UID that must remain stable.
5. Re-enable automated sync and pruning. Sync the operator Application first and the CRD Application afterward. The
   operator Application can remain `OutOfSync` while it retains resources that are pending pruning.

Do not delete the CRD Application or enable pruning for it before the v4-to-v5 migration succeeds. The legacy
GrafanaDashboard CRD remains supported for the converter and is not removed by this procedure.

CRDs in a Helm chart's `crds/` directory have a protected lifecycle. Argo CD updates CRDs that remain in the CRD chart,
but it does not automatically delete CRDs removed from that directory. Treat removal of obsolete CRDs as a separate
cluster-administration decision after confirming that no custom resources still use them.

Argo CD 3.3 or later is required for safe operator Application deletion. Starting with 3.3, Argo CD maps the chart's
Helm `pre-delete` cleanup hooks to the `PreDelete` phase.

Delete the operator Application first and wait until its cleanup hooks and foreground deletion complete. Delete the CRD
Application afterward if it is no longer needed. Deleting the CRD Application does not guarantee that Kubernetes CRDs
are removed. Deleting both Applications concurrently, or deleting the CRD Application first, can remove APIs that the
operator cleanup Jobs still need in deployments that track CRDs as ordinary manifests.

Keep managed custom-resource APIs, operators, and their RBAC available until managed resources finish finalizing.
Cluster RBAC cleanup runs afterward. Do not remove finalizers manually during ordinary cleanup.

### 2. Install the Operator

**Install from source:**

When installing from the published `v0.89.0` tag, save the
[release image overrides](docs/installation/deploy.md#pinning-release-images) as `release-images.yaml` and add
`--values release-images.yaml` to the Helm command below. This pins the project images to `0.89.0`.

```bash
# Install the operator from the same checkout as the CRDs
# This will automatically create a PlatformMonitoring resource with default configuration
helm install monitoring-operator charts/qubership-monitoring-operator \
  --skip-crds \
  --namespace monitoring \
  --create-namespace
```

With `global.privilegedRights=false`, the managed Grafana and VictoriaMetrics operators use namespace-scoped watches
and `Role` resources. The chart does not create operator-managed `ClusterRole` or `ClusterRoleBinding` resources for
those operators.
The chart also skips the `etcd-certs-to-secret` job, which needs cluster-wide access to read the etcd certificates.
To collect etcd metrics in this mode, create the `kube-etcd-client-certs` secret in the monitoring namespace yourself;
see [etcd metrics](docs/metrics-collection/metrics/etcd-metrics.md).

**What gets installed automatically:**

- **Monitoring Operator** - manages monitoring stack lifecycle
- **VictoriaMetrics Operator** - enabled
- **VictoriaMetrics Single** - time series database with 14d retention
- **VictoriaMetrics Agent** - metrics collector
- **VictoriaMetrics Alert** - alerting component
- **VictoriaMetrics AlertManager** - alert manager
- **VictoriaMetrics Auth** - authentication proxy
- **Grafana** - visualization with pre-built dashboards
- **Grafana Operator** - manages Grafana instances
- **kube-state-metrics** - Kubernetes metrics collector
- **node-exporter** - infrastructure metrics collector
- **Common Dashboards** - essential monitoring dashboards
- **Prometheus Rules** - basic alerting rules

**What's disabled by default:**

- All cloud exporters (AWS, Azure, GCP)
- All optional exporters (blackbox, cert, JSON, etc.)
- Prometheus Adapter for HPA
- Integrations (Graphite, Promxy)
- Grafana and VictoriaMetrics MCP servers

### 3. Verify Installation

```bash
# Check that monitoring operator is running
kubectl get pods -n monitoring -l "app.kubernetes.io/part-of=monitoring"

# Check PlatformMonitoring resource (created automatically by Helm)
kubectl get platformmonitoring -n monitoring

# Wait for all components to be ready
kubectl get pods -n monitoring
```

### 4. Access Your Monitoring

```bash
# Get Grafana admin password
kubectl get secret monitoring-grafana-admin -n monitoring -o jsonpath="{.data.password}" | base64 -d

# Port forward to access Grafana
kubectl port-forward -n monitoring svc/monitoring-grafana 3000:3000

# Open http://localhost:3000 (admin/password from above)
```

## Documentation

### Quick Guides

- **[Installation Guide][installation-guide]** - Detailed installation instructions
- **[Configuration Guide][configuration-guide]** - Complete configuration options
- **[Troubleshooting](docs/troubleshooting.md)** - Common issues and solutions

### MCP Integration

- **[Monitoring with MCP](docs/mcp/mcp-monitoring.md)** - Recommendations, architecture, security, and usage examples
- **[Grafana MCP](docs/mcp/mcp-grafana.md)** - Installation and configuration of `mcp-grafana`
- **[VictoriaMetrics MCP](docs/mcp/mcp-victoriametrics.md)** - Installation and configuration of `mcp-victoriametrics`
- **[Grafana MCP Helm Parameters](docs/installation/components/grafana-stack/mcp.md)** - Helm values reference
- **[VictoriaMetrics MCP Helm Parameters](docs/installation/components/victoriametrics-stack/mcp.md)** - Helm values reference

### API Reference

- **[PlatformMonitoring][platformmonitoring-api]** - Main custom resource reference
- **[PrometheusAdapter][prometheusadapter-api]** - HPA metrics adapter configuration

### Default Monitoring

- **[Metrics][default-metrics]** - Out-of-the-box metrics collection
- **[Alerts][default-alerts]** - Pre-configured alerting rules
- **[Dashboards][default-dashboards]** - Built-in Grafana dashboards

### Examples

- **[Service Monitoring][service-monitoring-examples]** - Monitor your applications
- **[Cloud Watch Integration][cloudwatch-exporter-example]** - Cloud provider integrations

### Architecture Overview

- **[Architecture Overview][architecture-overview]** - Detailed system architecture

[architecture-overview]: https://netcracker.github.io/qubership-monitoring-operator/architecture/
[cloudwatch-exporter-example]: https://netcracker.github.io/qubership-monitoring-operator/examples/components/cloudwatch-exporter-config/
[configuration-guide]: https://netcracker.github.io/qubership-monitoring-operator/configuration/
[default-alerts]: https://netcracker.github.io/qubership-monitoring-operator/defaults/alerts/
[default-dashboards]: https://netcracker.github.io/qubership-monitoring-operator/defaults/dashboards/overall-platform-health/
[default-metrics]: https://netcracker.github.io/qubership-monitoring-operator/defaults/metrics/
[installation-guide]: https://netcracker.github.io/qubership-monitoring-operator/installation/
[platformmonitoring-api]: https://netcracker.github.io/qubership-monitoring-operator/api/platform-monitoring/
[prometheusadapter-api]: https://netcracker.github.io/qubership-monitoring-operator/api/prometheus-adapter/
[service-monitoring-examples]: https://netcracker.github.io/qubership-monitoring-operator/examples/

## Contributing

We welcome contributions! Please see our [Contributing Guide](CONTRIBUTING.md) for details.

### Development Setup

```bash
# Clone the repository
git clone https://github.com/Netcracker/qubership-monitoring-operator.git
cd qubership-monitoring-operator

# Install dependencies
go mod download

# Run tests
make test

# Run locally
make run
```

#### Deploying images built from source

As an alternative to `make run`, follow the
[development image overrides](docs/installation/deploy.md#deploying-images-built-from-source) to install the chart
with images from your development build.

### Releasing

The `Monitoring Operator Release` workflow (`.github/workflows/docker-release.yaml`) releases `main` or a
`release/**` branch. Blank `version` and `appVersion` inputs default to the `Chart.yaml` values, so on `main` it
releases the `appVersion` that `main` already carries. Explicit versions are for `release/**` branches only: `main`
changes its versions through pull requests. The workflow tags `v<appVersion>` and publishes the operator,
integration tests, etcd certificate helper, and monitoring transfer images with the exact `appVersion` tag for
Linux AMD64 and ARM64. It then drafts the GitHub release, uploads the assets from the tagged commit, and opens a
`chore: bump version to <next patch>` pull request against the released branch. Publish the draft before merging
that pull request. Both steps must be complete before the next release on the same branch. A dry run builds the
images with the resolved chart and application versions without publishing them.

For a transient failure, check the release tag on GitHub before rerunning failed jobs. A failed push step can mean
that the runner lost the response after GitHub accepted the tag. If the tag exists, start a new workflow run on the
same release branch with `resume-tag` set to that tag. Leave `version` and `appVersion` blank. If the tag is absent,
rerun the failed jobs after correcting the cause. For example, to resume a release from `main`:

```bash
gh workflow run docker-release.yaml --ref main -f resume-tag=vX.Y.Z -f dry-run=false
```

Replace `vX.Y.Z` with the partial release's tag. The workflow uses the tagged source and publishes the missing
artifacts while keeping the existing tag and image aliases. A live resume accepts the branch's current release
or the preceding patch after a version bump, while the tag for the new version is still absent.

The `Auto Release` workflow starts a release when `main` has unreleased changes and either a security alert was
fixed after the latest release or about a month has passed. It counts Dependabot fixes for shipped runtime
dependencies and source code scanning fixes. It decides after the weekly security scan and on Mondays in case the
scan did not run. Grype and Trivy image alerts are excluded from the early release decision until it can compare
the released image with the current `main` image.
GitHub classifies `go.mod` dependencies as runtime, so an otherwise eligible Dependabot fix in the root Go module
can start an early release even if only tests use that dependency.
An open draft or an unmerged version bump pull request defers the release. A failed release run on `main` pauses
automatic releases until a release succeeds, including a successful retry for the same version.

If the chart on `main` still points to the latest published version and there is no successful release run on
`main`, Auto Release opens the next version bump pull request without publishing. After that PR is merged, the
normal security and monthly rules determine when the next version is released.

The workflow opens the bump pull request with a GitHub App token, so that the required checks start. Install an App
with read and write access to contents and pull requests on the repository, then set its client ID in the
`GH_BUMP_VERSION_APP_CLIENT_ID` variable and its private key in the `GH_BUMP_VERSION_APP_KEY` secret. Without the
App, the workflow falls back to `GITHUB_TOKEN`. That needs **Allow GitHub Actions to create and approve pull
requests** under Settings > Actions > General. A maintainer can select **Approve workflows to run** on the pull
request to start its checks.

## License

This project is licensed under the Apache License 2.0 - see the [LICENSE](LICENSE) file for details.

## Support

- **Documentation**: [Full Documentation](https://netcracker.github.io/qubership-monitoring-operator)
- **Issues**: [GitHub Issues](https://github.com/Netcracker/qubership-monitoring-operator/issues)

## Star History

If this project helped you, please consider giving it a star!

---

**Ready to get started?** Follow our [Quick Start guide](#quick-start) and have monitoring running in minutes!
