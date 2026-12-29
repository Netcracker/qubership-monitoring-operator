# Network Latency Exporter

* [Network Latency Exporter](#network-latency-exporter)
  * [Overview](#overview)
  * [Documents](#documents)
  * [Releases](#releases)
  * [How to start](#how-to-start)
    * [Build](#build)
      * [Local build](#local-build)
    * [Deploy to k8s](#deploy-to-k8s)
      * [Pure helm](#pure-helm)
    * [Smoke tests](#smoke-tests)
    * [How to debug](#how-to-debug)
    * [How to troubleshoot](#how-to-troubleshoot)
  * [Evergreen strategy](#evergreen-strategy)

## Overview

The `network-latency-exporter` is a service which collects RTT and TTL metrics
for the list of target hosts and sends collected data to an InfluxDB instance or Prometheus.

It is possible to use `UDP`, `TCP` or `ICMP` network protocols to sent package during probes.

The service collects metrics with `mtr` tool which accumulates functionality of `ping` and `traceroute` tools.
Target hosts can be discovered automatically by retrieving all k8s cluster nodes.

The list of metrics collected by `network-latency-exporter` can be found [in metrics doc](docs/metrics.md)

## Documents

* [Installation](docs/installation.md)

## Releases

This snapshot comes from [qubership-network-latency-exporter][source] at
`3dbacc2872dd2e96bfc119fb4c50dd2bc48cf739`. Publication stays with the upstream repository until the
[component publication handover](../README.md#hand-over-publication).

[source]: https://github.com/Netcracker/qubership-network-latency-exporter/tree/3dbacc2872dd2e96bfc119fb4c50dd2bc48cf739

## How to start

### Build

#### Local build

Run these commands from `components/network-latency-exporter` on Linux or WSL.

```bash
export GOWORK=off
go test ./...
go build ./...
docker build -t network-latency-exporter:local .
```

### Deploy to k8s

Use this chart for a standalone release. To let the Monitoring Operator reconcile the workload,
set `networkLatencyExporter.install=true` on the stack release.
Keep the bundled exporter disabled when installing this chart alongside the stack.
Use `image` here or `networkLatencyExporter.image` in the stack to override the full image reference.

#### Pure helm

1. Create and fill the file `charts/network-latency-exporter/custom.values.yaml`
2. Run command:

    ```bash
    helm install -n <namespace> network-latency-exporter charts/network-latency-exporter -f charts/network-latency-exporter/custom.values.yaml
    ```

The standalone chart sets both `runAsUser: 0` and `runAsNonRoot: true` at pod level.
For a non-root smoke test, override the container UID with the image user and keep the container restrictions.
On a cluster without the Grafana and Prometheus CRDs, disable the optional resources as shown below.

```yaml
createGrafanaDashboards: false
serviceMonitor:
  enabled: false
containerSecurityContext:
  runAsUser: 2001
  runAsNonRoot: true
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
```

See the [installation guide](docs/installation.md#using-helm) for the permissions needed by `mtr`.

### Smoke tests

For a release and namespace named `network-latency-exporter`, check readiness and the metrics endpoint.

```bash
kubectl -n network-latency-exporter rollout status daemonset/network-latency-exporter
kubectl get --raw /api/v1/namespaces/network-latency-exporter/services/http:network-latency-exporter:metrics/proxy/metrics
```

Look for `network_latency_exporter_build_info`. The exporter excludes its own node from discovery,
so a single-node cluster cannot verify latency measurements between nodes.

### How to debug

It's possible to build and run local build of network-latency-exporter with connection to the Kubernetes.
It can be useful in case if you want to debug some functionality of network-latency-exporter.

To do it need:

1. Install `kubectl`, see [https://kubernetes.io/docs/tasks/tools/#kubectl](https://kubernetes.io/docs/tasks/tools/#kubectl)
2. Configure `kubectl` context to connect to necessary Kubernetes.

    General template that allow you configure a lot of contexts and switch between them:

    ```bash
    kubectl config set-cluster <namespace>/<url>/<user> --server=https://<kube_api_url>:<kube_api_port> --insecure-skip-tls-verify=true
    kubectl config set-context <namespace>/<url>/<user> --cluster=<namespace>/<url>/<user>
    kubectl config set-context <namespace>/<url>/<user> --user=<namespace>/<url>/<user>
    kubectl config set-credentials <namespace>/<url>/<user> --token=<token>
    kubectl config use-context <namespace>/<url>/<user>
    ```

    In future context can be switched using the command:

    ```bash
    kubectl config use-context <namespace>/<url>/<user>
    ```

    Or using the special tools like `kubectx` and `kubens` [https://github.com/ahmetb/kubectx](https://github.com/ahmetb/kubectx)

3. Configure your IDE (Visual Studio Code) to build and run network-latency-exporter in debug mode:

    ```json
    {
        "version": "0.2.0",
        "configurations": [
            {
                "name": "Launch Package",
                "type": "go",
                "request": "launch",
                "mode": "auto",
                "program": "${workspaceFolder}/cmd/main.go"
            }
        ]
    }
    ```

4. Scale down to 0 replicas or remove network-latency-exporter in the Kubernetes to avoid conflicts
5. Run the local network-latency-exporter in debug mode

### How to troubleshoot

Check details in [Troubleshooting Guide](docs/troubleshooting.md).

## Evergreen strategy

To keep the component up to date, the following activities should be performed regularly:

* vulnerabilities fixing
* bug-fixing, improvement and feature implementation for exporter
