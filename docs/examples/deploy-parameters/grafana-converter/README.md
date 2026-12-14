# Grafana converter deploy parameters

Helm values for the [Grafana converter](../../../installation/components/grafana-stack/grafana-converter.md).

| File                                                       | Use it when                                                                                   |
| ---------------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| [privileged-values.yaml](privileged-values.yaml)           | The release has cluster-wide rights. Converts selected legacy dashboards from all namespaces. |
| [non-privileged-values.yaml](non-privileged-values.yaml)   | The release has no cluster-wide rights. Converts legacy dashboards from listed namespaces.    |
| [disabled-values.yaml](disabled-values.yaml)               | No product publishes legacy dashboards.                                                       |

Use a published checkout of `v0.89.0` or later that matches your installed CRDs once the release is available.
Until then, use a `main` checkout that contains this example and follow the
[development image overrides](../../../installation/deploy.md#deploying-images-built-from-source).
Run this command from that checkout to apply a converter values file on top of your other values:

```bash
helm upgrade --install monitoring-operator charts/qubership-monitoring-operator \
  --namespace monitoring \
  --skip-crds \
  --values docs/examples/deploy-parameters/grafana-converter/privileged-values.yaml
```

For a namespaced guest beside a privileged host, use the
[namespaced guest example](../namespaced-guest/README.md) instead.
