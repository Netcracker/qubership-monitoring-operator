# network-latency-exporter

## Install the exporter

The monitoring stack keeps the exporter disabled by default. To enable it, install the current
PlatformMonitoring CRD and operator image, then use these stack values.

```yaml
networkLatencyExporter:
  install: true
  paused: false
  # image: registry.example.org/network-latency-exporter:your-build
```

The operator runs the exporter in a separate DaemonSet. Override the full image reference to run a build
from this repository. The default continues to use the upstream release.
Helm writes the resolved configuration to `spec.networkLatencyExporter` on PlatformMonitoring.
The controller maintains the DaemonSet, Service, optional ServiceAccount and optional ServiceMonitor.
For a direct CR, specify at least `install: true` and `image`. Set `serviceMonitor.enabled: true` to opt in
to scraping with the ServiceMonitor CRD installed. Align `serviceAccountName` and `createServiceAccount`
with the account that has node discovery permissions. To switch from a managed account to an external one,
create the external account under a different name first. The controller rejects missing accounts and
refuses to treat its own account as external. With `serviceAccount.create=false`, an explicitly empty
name selects `default`. Set an explicit name when creating a cluster binding. Review its permissions first.

For a managed account, Helm creates the ClusterRoleBinding without subjects. The operator adds the
configured account after checking its Kubernetes UID against `status.networkLatencyExporterUIDs` on
PlatformMonitoring. The controller records each child UID at creation. It refuses to adopt or delete
a replacement object with the same name. Update the CRD before installing the new controller.
Use a dedicated name. The names of accounts used by sibling controllers remain reserved even when
those components are paused. Disabling the exporter or deleting PlatformMonitoring revokes the grant.
When the operator manages a binding, it checks for stale grants at startup and watches owned ServiceAccounts
even with `WATCH_BASED_RECONCILE=false` and `RECONCILIATION_INTERVAL=0`.
For an external account, Helm sets the subject directly. On OpenShift, if you supply your own ClusterRole,
ensure the operator can bind that role when it manages the subject.

Choose a dedicated `networkLatencyExporter.name`. The operator rejects Service names reserved by
other controllers, including `node-exporter` and `kube-state-metrics`, even when they are disabled.
With ServiceMonitor enabled, also avoid their namespace-prefixed monitor names. Sibling controllers
can delete these resources during cleanup.

Helm authorizes the selected external account and image in the operator Deployment. For a direct CR
with `createServiceAccount: false`, an administrator must set `NETWORK_LATENCY_EXPORTER_EXTERNAL_ACCOUNT`
on the operator to `<namespace>/<CR name>/<service account>@<exporter image>`. Use a dedicated account
with only the permissions the exporter needs. Changing the account or image requires new approval.
While this authorization is configured, the exporter controller cannot create a managed account
with the same name in that namespace, even if the external account is temporarily absent.

| Stack values | Where they take effect |
| ------------ | ---------------------- |
| `install`, `paused` | PlatformMonitoring lifecycle and reconciliation |
| `name`, `image`, `extraArgs`, `resources`, `securityContext` | DaemonSet and container |
| `priorityClassName`, `affinity`, `nodeSelector`, `tolerations` | Pod scheduling |
| `labels`, `annotations`, `additionalLabels` | DaemonSet and Pod metadata. Extra labels apply only to the DaemonSet. |
| `requestTimeout`, `timeout`, `packetsNum`, `packetSize` | Probe timing and packet configuration |
| `checkTarget`, `discoverEnable`, `latencyTypes` | Probe protocols, discovery and collectors |
| `serviceAccount.create`, `serviceAccount.name` | CR fields `createServiceAccount` and `serviceAccountName` |
| `serviceMonitor.enabled`, `interval`, `scrapeTimeout` | Optional ServiceMonitor and its endpoint |
| `rbac.allowNetRaw`, `rbac.privileged` | Operator deployment settings controlled by the stack administrator |
| `rbac.createClusterRole`, `rbac.createClusterRoleBinding` | Helm resources when cluster access is enabled |
| `rbac.setupSecurityContext` | Helm PodSecurityPolicy on clusters that still serve that API |
| `createGrafanaDashboards` | Helm dashboard resources |

The container drops all capabilities by default. If `mtr` requires raw sockets, enable
`networkLatencyExporter.rbac.allowNetRaw=true` in the stack.
This permits `NET_RAW` only for the configured namespace, PlatformMonitoring, exporter name and image.
Use an immutable image digest and restrict access to the CR. Verify with
`kubectl -n monitoring exec ds/network-latency-exporter -- mtr -n -r -c 1 -j 127.0.0.1`.
The legacy `rbac.privileged` override grants full privileges only to the workload configuration approved
by the stack administrator. With that override, change the configuration through Helm. An unmatched CR
configuration fails reconciliation. Keep the override disabled for ordinary deployments.

Helm retains dashboards and cluster permissions. With `global.privilegedRights=false`, an administrator
must grant the exporter ServiceAccount permission to list and watch nodes for discovery.
The operator does not grant itself cluster access.

## Upgrade and verify

For an older release that creates the DaemonSet directly, use a staged upgrade. Plan for a gap in
collection and a possible change to the Service IP. The chart rejects a live upgrade over a legacy
DaemonSet from the same Helm release. Offline rendering cannot detect that workload.

1. With the old chart and the existing release values, set `networkLatencyExporter.install=false`.
   Wait until Helm has removed the old exporter resources.
2. Apply the updated PlatformMonitoring CRD. Upgrade the stack with the exporter still disabled.
   Pin `monitoringOperator.image` to a new version that includes the reconciler and verify the rollout.
3. Enable the exporter with `install: true` and `paused: false`. Use the same operator image.
   Check any selectors on `app.kubernetes.io/managed-by`, which now identifies `monitoring-operator`.
   Restore external ServiceMonitor labels after the migration. The controller preserves additional labels
   on subsequent reconciliations.

Before rolling back to a version without the reconciler, disable the exporter in the current chart.
Wait for the four managed resources to disappear and the exporter condition to become Disabled or absent.
Roll back to the revision with the exporter disabled before enabling the old workload.

Check the condition with reason `ReconcileNetworkLatencyExporterStatus` in
`kubectl -n monitoring get platformmonitoring platformmonitoring -o yaml`.
`Ready` means every desired DaemonSet pod is updated, ready and available.
`NoTargets` means the observed DaemonSet has no eligible nodes. The stack can finish reconciliation
in this state. Check the metrics endpoint separately to verify collection. A single node has no peer for inter-node RTT.

Set `paused: true` to suspend reconciliation. Resume before disabling the exporter.
Setting `install: false` on the CR removes managed resources. Disabling the component in the stack also
removes Helm-managed extras and can leave an explicit disabled section in the CR.
Persist changes in the Helm values for future upgrades.

Helm 4 can report a field ownership conflict if you changed `install` or `paused` with `kubectl patch`.
To disable the exporter in this case, first set both fields to false with the same field manager.
Wait for cleanup, then repeat the Helm upgrade with `networkLatencyExporter.install=false`.

```bash
kubectl -n monitoring patch platformmonitoring platformmonitoring --type merge \
  -p '{"spec":{"networkLatencyExporter":{"paused":false,"install":false}}}'
```

## Recover an unconfirmed creation

If Kubernetes creates a resource but the response is lost, the exporter condition reports
`unconfirmed creation`. A `pending:<attempt-id>` value (or an empty value from an earlier build) in
`status.networkLatencyExporterUIDs` identifies the pending `Kind/name`. The operator cannot safely adopt or
delete that object without its original UID.

1. Check Kubernetes audit records for the outcome of the original create request. A missing resource
   alone is inconclusive because the request may still complete. If the outcome is unclear, stop and investigate.
2. If the request succeeded, compare the response UID with the live UID in the same namespace.
   Have a cluster administrator delete only a verified match with a UID precondition. Leave any
   replacement intact and choose a distinct exporter name if needed.
3. Once the request has finished and the original object is gone, have an administrator remove only
   the corresponding pending entry through the PlatformMonitoring status subresource. Check the resource
   version and exact pending value in the same patch to avoid overwriting a concurrent update.
4. Resume reconciliation if paused. Verify the exporter condition and, if enabled, the new resource UID.

## Node access while paused

If the operator cannot read a managed ServiceAccount, it suspends the existing node discovery grant
and retries verification even while the exporter is paused. It restores the grant only when the
PlatformMonitoring and ServiceAccount UIDs still match and the Helm binding still approves that account.

## Parameters

**Important**: In some cases, TCP and UDP probes can show large packet loss not due to network problems, but due to system
settings. The `net.ipv4.icmp_ratelimit` kernel parameter with a default value of `1000` prevents a node from sending "
ICMP time in-transit exceeded" reply immediately, so `mtr` utility which is used in `network-latency-exporter` shows
losses.

Address **Important**: Please note that memory consumption by network-latency-exporter depends on number of nodes where
exporter will be installed and depends on number of using protocols.

The main formula is:

```bash
10Mi + (5Mi * (<number_of_nodes_in_cluster> - 1) * <number_of_protocols>)
```

_To avoid this behavior, set kernel variable `net.ipv4.icmp_ratelimit = 0` on all nodes._

<!-- markdownlint-disable line-length -->
| Field                         | Description                                                                                                                                                                                                               | Scheme                                                                                                                       |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| paused                        | Suspend workload reconciliation while the exporter remains installed.                                                                                                                                                     | bool                                                                                                                         |
| rbac.allowNetRaw              | Allow raw sockets for the configured workload and image. Defaults to false.                                                                                                                                               | bool                                                                                                                         |
| serviceMonitor.scrapeTimeout  | Timeout for a metrics scrape.                                                                                                                                                                                             | string                                                                                                                       |
| install                       | Enable the exporter in PlatformMonitoring.                                                                                                                                                                                | bool                                                                                                                         |
| name                          | A name of the microservice to deploy with. This name is used as the name of the microservice deployment and in labels.                                                                                                    | string                                                                                                                       |
| image                         | A Docker image to be used for the network-latency-exporter deployment.                                                                                                                                                    | string                                                                                                                       |
| rbac.createClusterRole        | Allow creating ClusterRole. If set to `false`, ClusterRole must be created manually.                                                                                                                                      | bool                                                                                                                         |
| rbac.createClusterRoleBinding | Allow creating ClusterRoleBinding. If set to `false`, ClusterRoleBinding must be created manually.                                                                                                                        | bool                                                                                                                         |
| rbac.setupSecurityContext     | Allow creating PodSecurityPolicy or SecurityContextConstraints. If set to `false`, PodSecurityPolicy / SecurityContextConstraints must be created manually.                                                               | bool                                                                                                                         |
| rbac.privileged               | If `true`, set parameters in PSP or SCC for ability to running container in the privileged mode and set `privileged: true` to the security context in the exporter's container.                                           | bool                                                                                                                         |
| createGrafanaDashboards       | Allow creating Grafana Dashboards `Network Latency Overview` and `Network Latency Details`.                                                                                                                               | bool                                                                                                                         |
| serviceAccount.create         | Allow creating ServiceAccount. If set to `false`, ServiceAccount must be created manually.                                                                                                                                | bool                                                                                                                         |
| serviceAccount.name           | Provide a name in place of network-latency-exporter for ServiceAccount.                                                                                                                                                   | string                                                                                                                       |
| extraArgs                     | The level of application logging may be set using extraArgs. Set `INFO` or `DEBUG` to see informative messages about metrics collection.                                                                                  | []string                                                                                                                     |
| discoverEnable                | Allow enabling/disabling script for discovering nodes IP.                                                                                                                                                                 | bool                                                                                                                         |
| requestTimeout                | The response time for each packet sent which the application waits response, in seconds.                                                                                                                                  | integer                                                                                                                      |
| timeout                       | The metrics collection timeout. Can be calculated as `TIMEOUT = 10s + (REQUEST_TIMEOUT * PACKETS_NUM * <NUMBER_OF_PROTOCOLS>)`                                                                                            | string                                                                                                                       |
| packetsNum                    | The number of packets to send per probe.                                                                                                                                                                                  | integer                                                                                                                      |
| packetSize                    | The size of packet to sent in bytes.                                                                                                                                                                                      | integer                                                                                                                      |
| checkTarget                   | The comma-separated list of network protocols and ports (separated by ':') through which packets are sent. The supported protocols are: `UDP`, `TCP`, `ICMP`. If no port is specified for the protocol, port `1` is used. | string                                                                                                                       |
| serviceMonitor.enabled        | If true, a ServiceMonitor is created for a `prometheus-operator`.                                                                                                                                                         | bool                                                                                                                         |
| serviceMonitor.interval       | Scraping interval for Prometheus.                                                                                                                                                                                         | string                                                                                                                       |
| additionalLabels              | Allows specifying custom labels for DaemonSet of `network-latency-exporter`.                                                                                                                                              | object                                                                                                                       |
| resources                     | The resources that describe the compute resource requests and limits for single pods.                                                                                                                                     | [v1.ResourceRequirements](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#resourcerequirements-v1-core) |
| securityContext               | SecurityContext holds pod-level security attributes. Default for Kubernetes, `securityContext:{ runAsUser: 2001, fsGroup: 2001 }`.                                                                                        | [*v1.PodSecurityContext](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.35/#podsecuritycontext-v1-core)    |
| tolerations                   | Tolerations allow the pods to schedule onto nodes with matching taints.                                                                                                                                                   | []v1.Toleration                                                                                                              |
| nodeSelector                  | Defines which nodes the pods are scheduled on. Specified just as map[string]string. For example: \"type: compute\"                                                                                                        | map[string]string                                                                                                            |
| affinity                      | If specified, the pod's scheduling constraints                                                                                                                                                                            | *v1.Affinity                                                                                                                 |
| annotations                   | Map of string keys and values stored with a resource that may be set by external tools to store and retrieve arbitrary metadata. Specified just as map[string]string. For example: "annotations-key: annotation-value"    | map[string]string                                                                                                            |
| labels                        | Map of string keys and values that can be used to organize and categorize (scope and select) objects. Specified just as map[string]string. For example: "label-key: label-value"                                          | map[string]string                                                                                                            |
| priorityClassName             | PriorityClassName assigned to the Pods to prevent them from evicting.                                                                                                                                                     | string                                                                                                                       |
<!-- markdownlint-enable line-length -->

Example:

```yaml
networkLatencyExporter:
  install: true
  name: "network-latency-exporter"
  rbac:
    createClusterRole: true
    createClusterRoleBinding: true
    setupSecurityContext: true
    privileged: false
  createGrafanaDashboards: true
  serviceAccount:
    create: true
    name: "network-latency-exporter"
  image: ghcr.io/netcracker/qubership-network-latency-exporter:latest
  resources:
    limits:
      cpu: 200m
      memory: 256Mi
    requests:
      cpu: 100m
      memory: 128Mi
  securityContext:
    runAsUser: 2001
  tolerations: []
  nodeSelector: {}
  affinity: {}
  labels:
    label.key: label-value
  annotations:
    annotation.key: annotation-value
  priorityClassName: priority-class
  extraArgs:
    - "--log.level=debug"
  requestTimeout: 5
  timeout: 60s
  packetsNum: 10
  packetSize: 64
  checkTarget: "UDP:80,TCP:80,ICMP"
  serviceMonitor:
    enabled: true
    interval: 30s
```
