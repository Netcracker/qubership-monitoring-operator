"""Exercise the controller and exporter together in an isolated namespace with installed CRDs."""

import json
import subprocess
import sys
import time
import uuid
from contextlib import ExitStack
from pathlib import Path
from urllib.parse import quote

operator, exporter = sys.argv[1:]
namespace = "nle-ci-" + uuid.uuid4().hex[:8]
name = "network-latency-exporter"
platform = "platformmonitoring/platformmonitoring"


def kubectl(*args, body=None):
    timeout = "200s" if args[0] in ("wait", "rollout") else "30s"
    scope = [] if args[1] in ("namespace", "clusterrole", "clusterrolebinding") else ["-n", namespace]
    return subprocess.check_output(
        ["kubectl", "--request-timeout=" + timeout, *scope, *args], text=True,
        input=json.dumps(body) if body else None,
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


def run():
    subprocess.run([
        "helm", "install", "monitoring-operator", "charts/qubership-monitoring-operator",
        "-n", namespace, "--skip-crds", "-f", str(Path(__file__).with_suffix(".yaml")),
        "--set-string", "monitoringOperator.image=" + operator,
        "--set-string", "networkLatencyExporter.image=" + exporter,
    ], check=True, stdout=subprocess.DEVNULL)
    kubectl("rollout", "status", "deployment/monitoring-operator", "--timeout=180s")
    assert get("deployment/monitoring-operator")["spec"]["template"]["spec"]["containers"][0]["image"] == operator
    cr = get(platform)
    assert cr["spec"]["networkLatencyExporter"]["image"] == exporter
    resources = [kind + "/" + name for kind in ("daemonset", "service", "servicemonitor")]
    for resource in resources:
        kubectl("wait", "--for=create", resource, "--timeout=180s")
        assert any(o["uid"] == cr["metadata"]["uid"] for o in get(resource)["metadata"]["ownerReferences"])
    kubectl("rollout", "status", resources[0], "--timeout=180s")
    ds = get(resources[0])
    assert ds["status"]["numberReady"] > 0
    assert ds["spec"]["template"]["spec"]["containers"][0]["image"] == exporter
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
