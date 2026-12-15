---
icon: lucide/rocket
---

# Deployment Guide

This guide covers the deployment process for the Qubership Monitoring Operator using Helm.

!!! warning "Supported cluster versions"
    The chart requires Kubernetes 1.25+ or OpenShift 4.12+.

## Overview

This chart installs Monitoring Operator which can create/configure/manage Prometheus/VictoriaMetrics
and related components in Kubernetes/OpenShift.

The default installation includes VictoriaMetrics Operator, AlertManager, Exporters, and configuration
for scraping the Kubernetes/OpenShift infrastructure.

## Quick Start

Check out a published tag from [GitHub Releases](https://github.com/Netcracker/qubership-monitoring-operator/releases).
Use the CRD and operator charts from that same checkout.

### Pinning release images

The published `v0.89.0` checkout includes chart `1.6.1` with `:main` image defaults. The three release images are
available under `:0.89.0`. To pin them when installing from that checkout, save these overrides in your deployment
values file and pass it to Helm with `--values`:

```yaml
monitoringOperator:
  image: ghcr.io/netcracker/qubership-monitoring-operator:0.89.0
etcdCertsJob:
  image: ghcr.io/netcracker/qubership-etcd-certs-to-secret:0.89.0
integrationTests:
  image: ghcr.io/netcracker/qubership-monitoring-int-tests:0.89.0
```

Apply these overrides after any example values files that set the same images.

### Basic Installation

To install the chart with the release name `monitoring-operator`:

```bash
helm install monitoring-operator charts/qubership-monitoring-operator
```

### Installation with Custom Namespace

```bash
helm install monitoring-operator charts/qubership-monitoring-operator \
  --namespace monitoring \
  --create-namespace
```

### Installation with Custom Values

```bash
helm install monitoring-operator charts/qubership-monitoring-operator \
  --namespace monitoring \
  --create-namespace \
  --values custom-values.yaml
```

## Deploying images built from source

The chart on `main` pins the project images to `appVersion`. After a version bump, this can be the next release,
whose images are published when the release is built. To install from a development checkout, set the registry and tag
to images that match your checkout. The example uses the project's `main` images.

Run the CRD and Helm commands from the same checkout. For a profile that manages CRDs separately, follow its CRD
procedure and add the image overrides to its Helm command.

```bash
registry=ghcr.io/netcracker
tag=main
kubectl apply --server-side --force-conflicts -f charts/qubership-monitoring-crds/crds/
helm install monitoring-operator charts/qubership-monitoring-operator \
  --skip-crds --namespace monitoring --create-namespace \
  --set "monitoringOperator.image=${registry}/qubership-monitoring-operator:${tag}" \
  --set "etcdCertsJob.image=${registry}/qubership-etcd-certs-to-secret:${tag}"
```

To install the integration tests too, add `--set integrationTests.install=true` and
`--set "integrationTests.image=${registry}/qubership-monitoring-int-tests:${tag}"`.

## Ingress Configuration

Ingress is enabled by default. You have several options for configuration:

### Automatic Host Configuration

If you want `host` to be installed automatically, specify these parameters:

```yaml
CLOUD_PUBLIC_URL: <public_url.com>
NAMESPACE: <monitoring>
```

Ingress `host` will be set as `<component>-{{ .Values.NAMESPACE }}.{{ .Values.CLOUD_PUBLIC_URL }}`.

Examples:

- grafana-monitoring.public_url.com
- victoriametrics-monitoring.public_url.com
- alertmanager-monitoring.public_url.com

### Manual Host Configuration

You can specify ingress configuration for each component individually:

```yaml
grafana:
  ingress:
    install: true
    host: grafana.example.com
    annotations:
      kubernetes.io/ingress.class: nginx
      cert-manager.io/cluster-issuer: letsencrypt-prod
    tls:
      - secretName: grafana-tls
        hosts:
          - grafana.example.com

victoriametrics:
  vmsingle:
    ingress:
      install: true
      host: victoriametrics.example.com

alertmanager:
  ingress:
    install: false  # Disable ingress for AlertManager
```

## Gateway API Configuration

You can expose UI endpoints using Gateway API HTTPRoutes. Gateway settings are configured once at the chart root,
and each component can define its own `httpRoute` section with hostnames, parent references, matches, and filters.
More info in [HTTPRouteSpec](https://gateway-api.sigs.k8s.io/reference/api-spec/main/spec/#httproute).

The operator supports HTTPRoutes for Prometheus, AlertManager, Grafana, Pushgateway, VmSingle, VmSelect,
VmAgent, VmAlertManager, VmAlert, and VmAuth.

Supported `httpRoute` fields:

<!-- markdownlint-disable line-length -->
| Field             | Description                                                                                                                         |
| ----------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| `install`         | Enables HTTPRoute reconciliation for the component. If omitted, it is treated as `false`.                                           |
| `hostnames`       | Overrides generated hostnames. If omitted, the component ingress host is used.                                                      |
| `parentRefs`      | Replaces (does not merge with) `gatewayApi.parentRefs` for this component. All parentRefs in one route must use the same API group. |
| `rules[].matches` | Raw Gateway API HTTPRoute match blocks.                                                                                             |
| `rules[].filters` | Raw Gateway API HTTPRoute filter blocks.                                                                                            |
<!-- markdownlint-enable line-length -->

`backendRefs` are managed by the operator and cannot be configured through `httpRoute.rules`.
When custom `rules` are set, the operator injects the component backend service and port into each rule,
**unless** the rule contains a `RequestRedirect` or `URLRewrite` filter — those filters replace the
backend destination, so `backendRefs` is omitted for those rules.

The operator logs HTTPRoute status warnings when the Gateway controller reports unhealthy parent status,
including empty `status.parents`, `Accepted=False`, or `ResolvedRefs=False`. These warnings do not fail
component reconciliation.

```yaml
gatewayApi:
  addIngressIgnoreAnnotation: true
  parentRefs:
    - name: gateway
      namespace: gateway-infra
      kind: Gateway
      group: gateway.networking.k8s.io

grafana:
  httpRoute:
    install: true
    parentRefs:
      - name: gateway
        namespace: gateway-infra
        sectionName: http
    hostnames:
      - grafana.example.com
    rules:
      - matches:
          - path:
              type: PathPrefix
              value: /
        filters:
          - type: URLRewrite
            urlRewrite:
              path:
                type: ReplacePrefixMatch
                replacePrefixMatch: /

victoriametrics:
  vmSingle:
    httpRoute:
      install: true
      hostnames:
        - vmsingle.example.com
```

### Customizing Ingress Routing and TLS Rules

You can define custom ingress routing rules for individual components using the `ingress.rules` parameter.
Refer to the ingress description in the
[official Kubernetes documentation](https://kubernetes.io/docs/concepts/services-networking/ingress/#ingress-rules).
For example:

```yaml
grafana:
  ingress:
    install: true
    rules:
      - host: grafana.example.com
        http:
          paths:
            - path: "/"
              pathType: Prefix
              backend:
                service:
                  name: "grafana-service"
                  port:
                    number: 3000
```

#### Configuring an Empty Host

It is also possible to configure an empty host value by specifying an empty string for either
the `ingress.host` parameter or within `ingress.rules[].host`:

**Option 1:**

```yaml
grafana:
  ingress:
    install: true
    host: ''
```

**Option 2:**

```yaml
grafana:
  ingress:
    install: true
    rules:
      - host: ''
```

#### Specifying Multiple TLS Secrets

To configure different TLS secrets for multiple hosts, use the `tls` parameter as shown below:

```yaml
grafana:
  ingress:
    install: true
    tls:
      - hosts:
          - host1.example.com
          - host2.example.com
        secretName: "grafana-custom-tls-secret"
      - hosts:
          - host3.example.com
        secretName: "grafana-another-custom-tls-secret"
```

## Deployment Examples

### Production Deployment

```yaml
# production-values.yaml
global:
  privilegedRights: true

victoriametrics:
  vmSingle:
    storage:
      storageClassName: fast-ssd
      accessModes:
        - ReadWriteOnce
      resources:
        requests:
          storage: 100Gi

grafana:
  persistence:
    enabled: true
    storageClassName: fast-ssd
    size: 10Gi
  ingress:
    install: true
    host: grafana.production.com
    annotations:
      kubernetes.io/ingress.class: nginx
      cert-manager.io/cluster-issuer: letsencrypt-prod

alertmanager:
  replicas: 3
  ingress:
    install: true
    host: alertmanager.production.com

# Enable additional exporters
blackboxExporter:
  install: true

certExporter:
  install: true
```

Deploy with:

```bash
helm install monitoring-operator charts/monitoring-operator \
  --namespace monitoring \
  --create-namespace \
  --values production-values.yaml
```

### Development Deployment

```yaml
# development-values.yaml
global:
  privilegedRights: true

# Minimal resource allocation
victoriametrics:
  vmSingle:
    resources:
      requests:
        cpu: 500m
        memory: 1Gi
      limits:
        cpu: 1000m
        memory: 2Gi

grafana:
  ingress:
    install: true
    host: grafana.dev.local

# Disable some components
blackboxExporter:
  install: false

certExporter:
  install: false
```

Deploy with:

```bash
helm install monitoring-operator charts/monitoring-operator \
  --namespace monitoring-dev \
  --create-namespace \
  --values development-values.yaml
```

### Namespaced guest beside cluster-wide monitoring

A second Helm release can run in another namespace beside a privileged host.
Host and guest are the same monitoring-operator product. The deployment team
supplies the namespaces the host operators watch.

Set `global.namespaceScope: true` on the guest so its VictoriaMetrics Operator
and Grafana Operator watch only the release namespace. The etcd certificate
job's cluster-scoped RBAC and SCC names must be unique. The core
`monitoring-operator` already watches its Pod namespace. Managed-workload
discovery stays at chart defaults.

`namespaceScope` does **not** flip `privilegedRights`. Leave
`privilegedRights: true` so the guest still gets ClusterRoles under unique
names. `privilegedRights: false` is Role-only RBAC and does not, by itself,
give the etcd job a unique ClusterRole name.

The host stays privileged. Set the same comma-separated namespace list, with
no spaces, on both host values:

- `victoriametrics.vmOperator.extraEnvs`, name `WATCH_NAMESPACE`
- `grafana.operator.watchNamespaces`

Name each namespace the host operators watch. Omit the guest namespace and
every namespace labeled `openshift.io/cluster-monitoring=true`. The list is
not every namespace except the guest. When a namespace is added or removed,
update the list and upgrade the host release. The host keeps its ClusterRoles.
This does not create a Role or RoleBinding in each listed namespace.
VictoriaMetrics Operator v0.73.1 selects VM scrape, rule, and alert-routing
inputs from every namespace on `WATCH_NAMESPACE`. Workload namespace selectors
do not narrow that list. The example list and the maintenance rules are in
[the host allow-list](../examples/deploy-parameters/namespaced-guest/README.md#host-namespace-allow-list).

Leave `WATCH_NAMESPACE` empty and the host VictoriaMetrics Operator watches
every namespace, including the guest. It reconciles guest VM custom resources,
and reconciliation denials for guest Deployments and StatefulSets stay in its
logs until the guest release is removed.

Always `--skip-crds` on the guest (CRDs stay with the host; see
[namespaced-guest/README.md](../examples/deploy-parameters/namespaced-guest/README.md)).
Small host/guest content differences are acceptable; a material CRD conflict
is handled manually when it arises. If the host node-exporter already binds
hostPort `9900`, set `nodeExporter.port` to another value (the example uses
`9901`).

Example values:
[host-values.yaml](../examples/deploy-parameters/namespaced-guest/host-values.yaml)
and
[values.yaml](../examples/deploy-parameters/namespaced-guest/values.yaml).

```bash
kubectl create namespace monitoring-test

helm upgrade --install monitoring-operator charts/qubership-monitoring-operator \
  --namespace monitoring \
  --skip-crds \
  --values docs/examples/deploy-parameters/namespaced-guest/host-values.yaml

helm install monitoring-operator-guest charts/qubership-monitoring-operator \
  --namespace monitoring-test \
  --skip-crds \
  --values docs/examples/deploy-parameters/namespaced-guest/values.yaml
```

### Cloud-Specific Deployments

#### AWS EKS

```yaml
# aws-values.yaml
publicCloudName: "aws"

victoriametrics:
  vmSingle:
    storage:
      storageClassName: gp3
      resources:
        requests:
          storage: 50Gi

cloudwatchExporter:
  install: true

# Use AWS Load Balancer Controller
grafana:
  ingress:
    install: true
    annotations:
      kubernetes.io/ingress.class: alb
      alb.ingress.kubernetes.io/scheme: internet-facing
      alb.ingress.kubernetes.io/target-type: ip
```

#### Azure AKS

```yaml
# azure-values.yaml
publicCloudName: "azure"

victoriametrics:
  vmSingle:
    storage:
      storageClassName: managed-premium
      resources:
        requests:
          storage: 50Gi

promitorAgentScraper:
  install: true

grafana:
  ingress:
    install: true
    annotations:
      kubernetes.io/ingress.class: azure/application-gateway
```

#### Google GKE

```yaml
# gcp-values.yaml
publicCloudName: "google"

victoriametrics:
  vmSingle:
    storage:
      storageClassName: ssd
      resources:
        requests:
          storage: 50Gi

stackdriverExporter:
  install: true

grafana:
  ingress:
    install: true
    annotations:
      kubernetes.io/ingress.class: gce
      kubernetes.io/ingress.global-static-ip-name: monitoring-ip
```

## Upgrading

To upgrade the chart with the release name `monitoring-operator`:

```bash
helm upgrade monitoring-operator charts/monitoring-operator
```

### Upgrade with New Values

```bash
helm upgrade monitoring-operator charts/monitoring-operator \
  --values updated-values.yaml
```

### Upgrade from Specific Version

```bash
helm upgrade monitoring-operator charts/monitoring-operator \
  --version 1.2.3
```

## Uninstalling

To uninstall the `monitoring-operator` deployment:

```bash
helm uninstall monitoring-operator
```

!!! warning "CRD Cleanup Required"
    This command removes all Kubernetes components associated with the chart but **does not remove CRDs**.
    Deleting CRDs causes the deletion of all resources of their type, including resources from other applications.

### Manual CRD Cleanup

CRDs created by this chart should be manually cleaned up if needed:

#### Kubernetes

```bash
kubectl delete crd grafanas.integreatly.org
kubectl delete crd grafanadashboards.integreatly.org
kubectl delete crd grafanadatasources.integreatly.org
kubectl delete crd grafananotificationchannels.integreatly.org
kubectl delete crd alertmanagers.monitoring.coreos.com
kubectl delete crd alertmanagerconfigs.monitoring.coreos.com
kubectl delete crd podmonitors.monitoring.coreos.com
kubectl delete crd probes.monitoring.coreos.com
kubectl delete crd servicemonitors.monitoring.coreos.com
kubectl delete crd thanosrulers.monitoring.coreos.com
kubectl delete crd customscalemetricrules.monitoring.netcracker.com
kubectl delete crd platformmonitorings.monitoring.netcracker.com
kubectl delete crd vmsingles.operator.victoriametrics.com
kubectl delete crd vmagents.operator.victoriametrics.com
kubectl delete crd vmalertmanagers.operator.victoriametrics.com
kubectl delete crd vmalerts.operator.victoriametrics.com
```

#### OpenShift

```bash
oc delete crd grafanas.integreatly.org
oc delete crd grafanadashboards.integreatly.org
oc delete crd grafanadatasources.integreatly.org
oc delete crd grafananotificationchannels.integreatly.org
oc delete crd alertmanagers.monitoring.coreos.com
oc delete crd alertmanagerconfigs.monitoring.coreos.com
oc delete crd podmonitors.monitoring.coreos.com
oc delete crd probes.monitoring.coreos.com
oc delete crd servicemonitors.monitoring.coreos.com
oc delete crd thanosrulers.monitoring.coreos.com
oc delete crd customscalemetricrules.monitoring.netcracker.com
oc delete crd platformmonitorings.monitoring.netcracker.com
oc delete crd vmsingles.operator.victoriametrics.com
oc delete crd vmagents.operator.victoriametrics.com
oc delete crd vmalertmanagers.operator.victoriametrics.com
oc delete crd vmalerts.operator.victoriametrics.com
```

## Troubleshooting

### Common Issues

1. **CRD Installation Failures**: Ensure you have sufficient permissions to create CRDs
2. **Storage Issues**: Verify StorageClass exists and has sufficient space
3. **Network Policies**: Check that network policies allow required communication
4. **Resource Constraints**: Ensure cluster has sufficient CPU/Memory resources

### Verification Commands

```bash
# Check pod status
kubectl get pods -n monitoring

# Check CRDs
kubectl get crd | grep -E "(monitoring|victoriametrics|grafana)"

# Check services
kubectl get svc -n monitoring

# Check ingress
kubectl get ingress -n monitoring
```

## Next Steps

After successful deployment:

1. **[Post-Deploy Checks](post-deploy-checks.md)** - Verify installation
2. **[Configuration](../configuration/README.md)** - Customize your setup
3. **[Storage](storage.md)** - Configure persistent storage
4. **[Component Configuration](components/)** - Fine-tune individual components
