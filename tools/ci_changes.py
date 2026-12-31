"""Select independent checks from a PR (merge base) or push (previous tip)."""

import argparse
import json
import os
import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
CONFIG_PATH = ROOT / ".github/docker-release-config.json"
VERSION = r"(?:0|[1-9][0-9]*)"


def load_config():
    config = json.loads(CONFIG_PATH.read_bytes())
    if not re.fullmatch(r"linux/[a-z0-9]+(?:,linux/[a-z0-9]+)*", config["platforms"]):
        raise ValueError("Invalid Docker platforms")
    names = set()
    for item in config["components"]:
        name = item["name"]
        if not re.fullmatch(r"[a-z0-9][a-z0-9._-]*", name) or name in names:
            raise ValueError(f"Invalid or duplicate image name: {name}")
        names.add(name)
        scope = item["scope"]
        if not isinstance(item["release"], bool):
            raise ValueError(f"Invalid release flag: {name}")
        if scope not in {"operator", "transfer"}:
            if not re.fullmatch(r"[a-z][a-z0-9-]*", scope) or scope in {"charts", "go"}:
                raise ValueError(f"Invalid component: {scope}")
            if item["release"] or item["context"] != f"components/{scope}":
                raise ValueError(f"Independent component in operator release: {name}")
            if not re.fullmatch(r"[A-Z][A-Z0-9_]+", item["sonar"]):
                raise ValueError(f"Invalid Sonar variable: {name}")
            module = ROOT / item["context"]
            if not (module / "go.mod").is_file():
                raise ValueError(f"Missing Go module: {name}")
            if item.get("integration") and (
                item["integration"] != f"test/component/{scope}.py" or not (ROOT / item["integration"]).is_file()
            ):
                raise ValueError(f"Invalid integration script: {name}")
        for field in ("file", "context"):
            if not item[field] or item[field].strip() != item[field] or Path(item[field]).is_absolute():
                raise ValueError(f"Invalid relative {field} for {name}")
            path = (ROOT / item[field]).resolve()
            if scope in {"operator", "transfer"}:
                if path.is_relative_to(ROOT / "components"):
                    raise ValueError(f"Invalid operator build path: {name}")
            elif not path.is_relative_to(ROOT / item["context"]):
                raise ValueError(f"File outside component: {name}")
            if not path.is_relative_to(ROOT) or not (path.is_file() if field == "file" else path.is_dir()):
                raise ValueError(f"Invalid {field} for {name}")
    if not any(item["release"] for item in config["components"]):
        raise ValueError("No release images")
    scopes = [item["scope"] for item in config["components"] if item["scope"] not in {"operator", "transfer"}]
    if len(scopes) != len(set(scopes)):
        raise ValueError("Duplicate component scope")
    return config


CONFIG = load_config()
MODULES = {c["scope"]: c for c in CONFIG["components"] if c["scope"] not in {"operator", "transfer"}}
STACK = {"go", "operator", "transfer", "charts"}
ALL = STACK | set(MODULES)


def checks(path):
    for name, module in MODULES.items():
        prefix = module["context"] + "/"
        if path.startswith(prefix):
            return set() if path.endswith(".md") or path.startswith(prefix + "docs/") else {name}
    if path.startswith("test/component/"):
        return ALL
    if path.startswith("charts/"):
        return {"charts", "transfer"}
    if path.startswith("docs/examples/deploy-parameters/"):
        return {"charts", "transfer"}
    if path.startswith("docs/"):
        return {"transfer"}
    if path.startswith("site/") or path.endswith(".md"):
        return set()
    if path.startswith((".github/workflows/link-checker.", ".github/workflows/deploy-docs.")):
        return set()
    if path.startswith("docker-transfer/"):
        return {"transfer"}
    if path.startswith(("controllers/", "api/v1/")) or path in {"go.mod", "go.sum"}:
        return {"operator", "go", "charts"}
    if path.startswith(("api/", "cmd/", "test/envtests/", "go.")) or path.endswith(".go"):
        return {"operator", "go"}
    if path.startswith("test/"):
        return {"operator"}
    if path.startswith(("scripts/tests/", "tools/crd-update/", "tools/verify-helm-",
                        "tools/verify-grafana-", "tools/verify-subchart-", "tools/boilerplate.")):
        return {"charts"}
    if path in {"LICENSE", ".lycheeignore", ".github/CODEOWNERS"}:
        return set()
    # Shared build settings and unrecognized paths must never skip a check.
    return ALL


def needs_integration(path):
    return path in {".github/workflows/integration-tests.yaml", ".github/expected-vm-cr-statuses.json"} or (
        path.startswith(("api/", "charts/", "cmd/", "controllers/", "test/robot-tests/"))
    )


def changed_build_inputs(ref):
    remote = json.loads(subprocess.check_output(["git", "show", ref + ":.github/docker-release-config.json"]))
    if remote.get("platforms") != CONFIG["platforms"]:
        return set(MODULES)
    previous = {item["scope"]: item for item in remote["components"] if "scope" in item}
    return {scope for scope, module in MODULES.items() if scope not in previous or any(
        module[key] != previous[scope][key] for key in ("name", "context", "file")
    )}


def component_is_current(scope, ref="FETCH_HEAD"):
    if scope in changed_build_inputs(ref):
        return False
    module = MODULES[scope]
    paths = subprocess.check_output([
        "git", "diff", "--no-renames", "--name-only", "-z", "HEAD", ref, "--", module["context"],
    ])
    return not any(scope in checks(os.fsdecode(path)) for path in paths.split(b"\0") if path)


def commit_id(value):
    if not re.fullmatch(r"[0-9a-f]{40}", value):
        raise ValueError("Expected a full Git commit SHA")
    return bytes.fromhex(value).hex()


def select(event, payload, pr_head=""):
    if event == "workflow_dispatch":
        ref = payload.get("ref", "")
        trusted = ref == "refs/heads/main" or re.fullmatch(r"refs/tags/v[^/]*", ref)
        dry_run = payload.get("inputs", {}).get("dry-run")
        if trusted and (dry_run is False or dry_run == "false"):
            return ALL, {"operator", "transfer"}, False
        return ALL, set(), False
    if event == "push" and payload.get("deleted"):
        return set(), set(), False
    if event == "push" and payload["ref"].startswith("refs/tags/") and "/" in payload["ref"][10:]:
        scope, tag = payload["ref"][10:].split("/", 1)
        if scope not in MODULES or not re.fullmatch(rf"v{VERSION}\.{VERSION}\.{VERSION}", tag):
            raise ValueError("Expected a registered component/vX.Y.Z tag")
        return {scope}, {scope}, False
    if event == "release" and "/" in payload["release"]["tag_name"]:
        return set(), set(), False
    if (event == "release" and payload["release"]["tag_name"].startswith("v")) or (
        event == "push" and payload["ref"].startswith("refs/tags/v")
    ):
        return STACK, {"operator", "transfer"}, event == "push"
    if event == "pull_request":
        pr = payload["pull_request"]
        revision = commit_id(pr["base"]["sha"]) + "..." + commit_id(pr["head"]["sha"])
    elif event == "push" and payload["ref"].startswith("refs/heads/"):
        # Never skip main, tags, or the PR itself. A stale or missing API response runs normal CI.
        if payload["ref"] != "refs/heads/main" and pr_head and pr_head == payload["after"]:
            return set(), set(), False
        revision = commit_id(payload["before"]) + ".." + commit_id(payload["after"])
    else:
        return ALL, set(), False

    # A missing base (new branch or force push) requires full validation.
    diff = subprocess.run(
        ["git", "diff", "--no-renames", "--name-only", "-z", "--end-of-options", revision, "--"],
        stdout=subprocess.PIPE, check=False,
    )
    integration_allowed = event == "pull_request" or payload["ref"] == "refs/heads/main"
    if diff.returncode or not diff.stdout:
        return ALL, set(), integration_allowed
    paths = os.fsdecode(diff.stdout).rstrip("\0").split("\0")
    selected = set()
    publish = set()
    for path in paths:
        targets = checks(path)
        selected.update(targets)
        if event != "push" or payload["ref"] != "refs/heads/main":
            continue
        # The transfer image ships documentation. CI-only edits must not republish images.
        if path in {
            ".github/workflows/build.yaml", ".github/workflows/integration-tests.yaml", "Makefile", ".dockerignore",
        }:
            publish.update({"operator", "transfer"})
        elif path == ".github/docker-release-config.json":
            publish.update(changed_build_inputs(commit_id(payload["before"])))
        elif targets != ALL:
            publish.update(targets & ({"operator", "transfer"} | set(MODULES)))
    return selected, publish, integration_allowed and any(map(needs_integration, paths))


def images(config, selected):
    return [item for item in config["components"] if item["scope"] in selected]


def release_images(config):
    # The shared release action accepts only the Docker build coordinates.
    return [{key: item[key] for key in ("name", "file", "context")}
            for item in config["components"] if item["release"]]


def matrices(selected):
    modules = [c for key, c in MODULES.items() if key in selected]
    tests = [c for key, c in MODULES.items() if c.get("integration") and (
        key in selected or "go" in selected or "charts" in selected
    )]
    cases = [dict(module, scenario="install") for module in tests]
    cases.extend(dict(m, scenario="migration") for m in tests if m["scope"] == "network-latency-exporter")
    return {"modules": modules, "component_tests": cases}


def component_publications(event, payload, candidates, enabled):
    if event != "push" or payload.get("deleted"):
        return []
    ref = payload["ref"]
    result = []
    for key, module in MODULES.items():
        if key not in enabled or key not in candidates:
            continue
        if ref == "refs/heads/main":
            version = "main"
        elif ref.startswith(f"refs/tags/{key}/v"):
            version = ref.split("/v")[-1]
        else:
            continue
        result.append(dict(module, version=version))
    return result


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--release", action="store_true")
    parser.add_argument("--all", action="store_true")
    parser.add_argument("--check-current", choices=MODULES)
    args = parser.parse_args()
    if args.check_current:
        print("current=" + json.dumps(component_is_current(args.check_current)))
        return
    config = CONFIG
    print("platforms=" + config["platforms"])
    if args.release:
        print("components=" + json.dumps(release_images(config)))
        return

    if args.all:
        for key, matrix in matrices(ALL).items():
            print(key + "=" + json.dumps(matrix))
        return
    event = os.environ["GITHUB_EVENT_NAME"]
    payload = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_bytes())
    if event == "workflow_dispatch":
        # The dispatch payload may contain a short ref. Use the runner's fully qualified ref.
        payload["ref"] = os.environ["GITHUB_REF"]
    selected, publish, integration = select(event, payload, os.environ.get("OPEN_PR_HEAD", ""))
    print("integration=" + json.dumps(integration))
    enabled = os.environ.get("PUBLISH_COMPONENTS", "").split()
    if os.environ.get("GITHUB_ACTOR") in {"dependabot[bot]", "renovate[bot]"}:
        publish = set()
        enabled = []
    for key, matrix in matrices(selected).items():
        print(key + "=" + json.dumps(matrix))
    print("component_publish=" + json.dumps(component_publications(event, payload, publish, enabled)))
    # Components always pass a read-only build before their separate publication.
    publish -= set(MODULES)
    for check in ("go", "charts"):
        print(f"{check}={json.dumps(check in selected)}")
    print("images=" + json.dumps(images(config, selected - publish)))
    print("publish=" + json.dumps(images(config, publish)))


if __name__ == "__main__":
    main()
