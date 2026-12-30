"""Exercise the controller and exporter together in an isolated namespace with installed CRDs."""

import argparse
import json
import subprocess
import time
import uuid
from contextlib import ExitStack
from pathlib import Path
from urllib.parse import quote

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("operator")
parser.add_argument("exporter")
parser.add_argument("--upgrade-from", type=Path, help="v0.89.0 chart in disposable Kind with legacy CRDs")
args = parser.parse_args()
operator, exporter = args.operator, args.exporter
namespace = "nle-ci-" + uuid.uuid4().hex[:8]
name = "network-latency-exporter"
platform = "platformmonitoring/platformmonitoring"
chart = Path("charts/qubership-monitoring-operator")
resources = [kind + "/" + name for kind in ("daemonset", "service", "servicemonitor", "serviceaccount")]


def kubectl(*args, body=None, stderr=None):
    timeout = "200s" if args[0] in ("wait", "rollout") else "30s"
    scope = [] if args[1] in ("namespace", "clusterrole", "clusterrolebinding") else ["-n", namespace]
    return subprocess.check_output(
        ["kubectl", "--request-timeout=" + timeout, *scope, *args], text=True,
        input=json.dumps(body) if body else None, stderr=stderr,
    ).strip()


def get(resource):
    return json.loads(kubectl("get", resource, "-o", "json"))


def wait_for(check, description):
    deadline = time.monotonic() + 180
    while time.monotonic() < deadline:
        if check():
            return
        time.sleep(3)
    raise TimeoutError(description)


def scrape(service, monitor):
    # Derive the target from the live ServiceMonitor, without requiring a second operator.
    endpoint = monitor["spec"]["endpoints"][0]
    labels = service["metadata"]["labels"]
    selector = monitor["spec"]["selector"]["matchLabels"]
    assert selector and all(labels.get(k) == v for k, v in selector.items())
    port = next(p["port"] for p in service["spec"]["ports"] if p["name"] == endpoint["port"])
    config = {"scrape_configs": [{
        "job_name": name, "scrape_interval": "5s", "scrape_timeout": "4s",
        "metrics_path": endpoint["path"], "scheme": endpoint["scheme"],
        "static_configs": [{"targets": [f"{name}:{port}"]}],
    }]}
    kubectl("create", "configmap", "prom", "--from-literal=prometheus.yml=" + json.dumps(config))
    kubectl("create", "-f", "-", body={
        "apiVersion": "v1", "kind": "Pod", "metadata": {"name": "prom"},
        "spec": {
            "automountServiceAccountToken": False,
            "volumes": [{"name": "config", "configMap": {"name": "prom"}}],
            "containers": [{
                "name": "prometheus",
                "image": "docker.io/prom/prometheus@"
                         "sha256:3c42b892cf723fa54d2f262c37a0e1f80aa8c8ddb1da7b9b0df9455a35a7f893",
                "volumeMounts": [{"name": "config", "mountPath": "/etc/prometheus"}],
                "readinessProbe": {"httpGet": {"path": "/-/ready", "port": 9090}},
            }],
        },
    })
    kubectl("wait", "--for=condition=Ready", "pod/prom", "--timeout=180s")
    query = quote('network_latency_exporter_build_info{job="' + name + '"} and on(job,instance) (up == 1)')
    url = f"/api/v1/namespaces/{namespace}/pods/prom:9090/proxy/api/v1/query?query={query}"
    wait_for(lambda: json.loads(kubectl("get", "--raw", url))["data"]["result"], "No live NLE metrics")
    print("Prometheus scraped network_latency_exporter_build_info from a healthy target", flush=True)


def stack(action, source, image, enabled, expect_rejection=False):
    result = subprocess.run([
        "helm", action, "monitoring-operator", str(source),
        "-n", namespace, "--skip-crds", "-f", str(Path(__file__).with_suffix(".yaml")),
        "--set-string", "monitoringOperator.image=" + image,
        "--set-string", "networkLatencyExporter.image=" + exporter,
        "--set", "networkLatencyExporter.install=" + str(enabled).lower(),
        "--set", "networkLatencyExporter.requestTimeout=5,networkLatencyExporter.packetsNum=7",
        "--set", "networkLatencyExporter.serviceMonitor.interval=45s",
    ], check=not expect_rejection, stdout=subprocess.DEVNULL, text=True,
        stderr=subprocess.PIPE if expect_rejection else None)
    if expect_rejection:
        assert result.returncode != 0, "Helm accepted a direct upgrade over a live legacy DaemonSet"
        assert "Disable the legacy Helm networkLatencyExporter first" in result.stderr, result.stderr
        return
    kubectl("rollout", "status", "deployment/monitoring-operator", "--timeout=180s")
    assert get("deployment/monitoring-operator")["spec"]["template"]["spec"]["containers"][0]["image"] == image


def check_workload():
    kubectl("rollout", "status", resources[0], "--timeout=180s")
    ds = get(resources[0])
    assert ds["status"]["numberReady"] > 0
    container = ds["spec"]["template"]["spec"]["containers"][0]
    assert container["image"] == exporter
    env = {item["name"]: item.get("value") for item in container["env"]}
    actual = {
        "REQUEST_TIMEOUT": env.get("REQUEST_TIMEOUT"),
        "PACKETS_NUM": env.get("PACKETS_NUM"),
        "interval": get(resources[2])["spec"]["endpoints"][0].get("interval"),
    }
    expected = {"REQUEST_TIMEOUT": "5", "PACKETS_NUM": "7", "interval": "45s"}
    assert actual == expected, f"Expected {expected}, got {actual}"


def wait_for_legacy_metrics():
    url = f"/api/v1/namespaces/{namespace}/services/{name}:metrics/proxy/metrics"
    last_error = "build metric missing"

    def ready():
        nonlocal last_error
        try:
            metrics = kubectl("get", "--raw", url, stderr=subprocess.PIPE)
        except subprocess.CalledProcessError as err:
            last_error = err.stderr.strip() if err.stderr else str(err)
            return False
        if "network_latency_exporter_build_info" in metrics:
            return True
        last_error = "build metric missing"
        return False

    try:
        wait_for(ready, "Legacy metrics unavailable")
    except TimeoutError as err:
        raise TimeoutError(f"{err}: {last_error}") from err


def check_upgrade_cluster():
    crd = "platformmonitorings.monitoring.netcracker.com"
    if not kubectl("config", "current-context").startswith("kind-"):
        raise RuntimeError("Run --upgrade-from only on a disposable Kind cluster with legacy CRDs")
    schema = get("crd/" + crd)["spec"]["versions"][0]["schema"]["openAPIV3Schema"]
    if "networkLatencyExporter" in schema["properties"]["spec"]["properties"]:
        raise RuntimeError("Expected the v0.89.0 PlatformMonitoring CRD")


def upgrade(legacy):
    # The legacy chart copies the image tag into a label, which cannot hold a 64-character digest.
    old = "ghcr.io/netcracker/qubership-monitoring-operator:0.89.0"
    stack("install", legacy, old, True)
    check_workload()
    uid = get(platform)["metadata"]["uid"]
    original = get(resources[0])["metadata"]
    assert original["annotations"]["meta.helm.sh/release-name"] == "monitoring-operator"
    assert not original.get("ownerReferences")
    wait_for(lambda: any(s.get("addresses") for s in get("endpoints/" + name).get("subsets", [])),
             "Legacy Service has no ready endpoints")
    wait_for_legacy_metrics()
    stack("upgrade", chart, operator, True, expect_rejection=True)
    assert get(resources[0])["metadata"]["uid"] == original["uid"]
    stack("upgrade", legacy, old, False)
    wait_for(lambda: not kubectl("get", *resources, "--ignore-not-found", "-o", "name"), "Legacy NLE still exists")
    kubectl("apply", "--server-side", "-f", str(chart / "crds/monitoring.netcracker.com_platformmonitorings.yaml"))
    stack("upgrade", chart, operator, False)
    assert not kubectl("get", *resources, "--ignore-not-found", "-o", "name")
    stack("upgrade", chart, operator, True)
    assert get(platform)["metadata"]["uid"] == uid


def check_node_binding(account, managed, allowed, *settings):
    # Use live lookups without creating any cluster permissions.
    result = subprocess.run([
        "helm", "template", "monitoring-operator", str(chart), "--dry-run=server", "-n", namespace,
        "-f", str(Path(__file__).with_suffix(".yaml")), "--set", "global.privilegedRights=true",
        "--set", "networkLatencyExporter.serviceAccount.create=" + str(managed).lower(),
        "--set-string", "networkLatencyExporter.serviceAccount.name=" + account,
        *settings, "--show-only", "charts/networkLatencyExporter/templates/clusterrolebinding.yaml",
    ], capture_output=True, text=True, check=False)
    if allowed:
        assert result.returncode == 0 and "kind: ClusterRoleBinding" in result.stdout, result.stderr
        if managed:
            assert "subjects:" not in result.stdout, result.stdout
            label = f'monitoring.netcracker.com/installation-namespace: "{namespace}"'
            assert label in result.stdout, result.stdout
        else:
            assert "subjects:" in result.stdout and f"name: {account}\n" in result.stdout, result.stdout
    else:
        assert result.returncode != 0 and "Refusing to bind node access" in result.stderr, result.stderr


def run():
    if args.upgrade_from:
        upgrade(args.upgrade_from)
    else:
        check_node_binding(name, managed=True, allowed=True)
        for account in ("monitoring-tests", "monitoring-node-exporter", "monitoring-alertmanager"):
            check_node_binding(account, managed=True, allowed=True)
        for sibling in ("blackboxExporter", "jsonExporter"):
            settings = ("--set", f"{sibling}.install=true,{sibling}.name=shared-exporter")
            check_node_binding("shared-exporter", True, False, *settings)
            check_node_binding("shared-exporter", False, True, *settings)
        stack("install", chart, operator, True)
    cr = get(platform)
    assert cr["spec"]["networkLatencyExporter"]["image"] == exporter
    for resource in resources:
        kubectl("wait", "--for=create", resource, "--timeout=180s")
        assert any(o["uid"] == cr["metadata"]["uid"] for o in get(resource)["metadata"]["ownerReferences"])
    check_workload()
    if not args.upgrade_from:
        check_node_binding(name, managed=True, allowed=True)
        check_node_binding("default", managed=True, allowed=False)
        check_node_binding("default", managed=False, allowed=True)
    wait_for(lambda: any(c.get("reason") == "ReconcileNetworkLatencyExporterStatus" and c["type"] == "Ready"
                         for c in get(platform).get("status", {}).get("conditions", [])), "NLE not Ready")
    if args.upgrade_from:
        print("Verified blocked direct upgrade and staged migration from v0.89.0", flush=True)
    # Delete one owned child to prove watch-based reconciliation, even with no periodic resync.
    original = get(resources[1])["metadata"]["uid"]
    kubectl("delete", resources[1], "--wait=false")
    wait_for(lambda: kubectl("get", resources[1], "--ignore-not-found", "-o", "jsonpath={.metadata.uid}")
             not in ("", original), "Service was not recreated")
    scrape(get(resources[1]), get(resources[2]))
    kubectl("patch", platform, "--type=merge", "-p", '{"spec":{"networkLatencyExporter":{"install":false}}}')
    wait_for(lambda: not kubectl("get", *resources, "--ignore-not-found", "-o", "name"), "Incomplete uninstall")
    print("Verified images, ownership, readiness, repair and uninstall", flush=True)


def provision(cleanup, resource, *args):
    kubectl("create", resource, namespace, *args)
    cleanup.callback(kubectl, "delete", resource, namespace, "--ignore-not-found", "--wait=false")


if args.upgrade_from:
    check_upgrade_cluster()

print("Testing in", namespace, flush=True)
with ExitStack() as cleanup:
    provision(cleanup, "namespace")
    # Namespace-scoped operators rely on an external grant for node discovery.
    provision(cleanup, "clusterrole", "--resource=nodes", "--verb=list,watch")
    provision(cleanup, "clusterrolebinding", "--clusterrole=" + namespace, "--serviceaccount=" + namespace + ":" + name)
    try:
        run()
    except Exception:
        print(kubectl("get", "pods,ds,svc,servicemonitor"))
        print(kubectl("get", "events", "--sort-by=.lastTimestamp")[-3000:])
        subprocess.run(["kubectl", "-n", namespace, "logs", "daemonset/" + name, "--tail=15"], check=False)
        raise
