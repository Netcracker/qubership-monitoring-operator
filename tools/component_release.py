"""Plan and pin independent component images for an operator release."""

import json
import os
import re
import subprocess
import sys

from tools.ci_changes import MODULES, ROOT, VERSION, component_is_current

STABLE = rf"{VERSION}\.{VERSION}\.{VERSION}"
CHARTS = ROOT / "charts/qubership-monitoring-operator/charts"


def versions(tags, prefix=""):
    return {tuple(map(int, tag.removeprefix(prefix).split("."))) for tag in tags
            if tag.startswith(prefix) and re.fullmatch(STABLE, tag.removeprefix(prefix))}


def semver(version):
    return ".".join(map(str, version))


def helper(module):
    chart = module["operatorChart"]
    if not re.fullmatch(r"[a-zA-Z0-9_-]+", chart):
        raise ValueError(f"Invalid operator chart: {chart}")
    return CHARTS / chart / "templates/_helpers.tpl"


def image(module):
    return "ghcr.io/netcracker/" + module["name"] + ":"


def pin(module, version=None):
    """Match only the quoted default, preserving the explicit Helm override."""
    path = helper(module)
    source = path.read_text(encoding="utf-8")
    pattern = rf'"{re.escape(image(module))}({STABLE})"'
    matches = re.findall(pattern, source)
    if len(matches) != 1:
        raise ValueError(f"Expected one stable image pin in {path}")
    if version is not None:
        if not re.fullmatch(STABLE, version):
            raise ValueError("Invalid component version")
        updated = re.sub(pattern, f'"{image(module)}{version}"', source)
        path.write_text(updated, encoding="utf-8")
    return matches[0]


def registry_tags(module):
    return subprocess.check_output([
        "gh", "api", "--paginate", f"/orgs/netcracker/packages/container/{module['name']}/versions?per_page=100",
        "--jq", ".[].metadata.container.tags[]",
    ], text=True).splitlines()


def plan_component(module, merged, tags, published):
    scope = module["scope"]
    prefix = scope + "/v"
    baseline = max(versions(merged, prefix), default=None)
    current = versions([pin(module)]).pop()
    if baseline and component_is_current(scope, "refs/tags/" + prefix + semver(baseline)):
        if baseline < current:
            raise ValueError(f"Refusing to downgrade {scope} from {semver(current)}")
        selected = baseline
        reserve = False
    else:
        # The old repository may already own versions above the current Helm pin.
        major, minor, patch = max(versions(tags, prefix) | versions(published) | {current})
        selected = major, minor, patch + 1
        reserve = True
    version = semver(selected)
    return dict(module, version=version, tag=prefix + version, reserve=reserve, image=image(module) + version)


def plan(enabled):
    unknown = set(enabled) - MODULES.keys()
    if unknown:
        raise ValueError(f"Unknown components: {sorted(unknown)}")
    if not enabled:
        return []
    tags = subprocess.check_output(["git", "tag", "--list"], text=True).splitlines()
    merged = subprocess.check_output(["git", "tag", "--merged", "HEAD"], text=True).splitlines()
    return [plan_component(m, merged, tags, registry_tags(m)) for scope, m in MODULES.items() if scope in enabled]


def apply(entries):
    for entry in entries:
        module = MODULES[entry["scope"]]
        pin(module, entry["version"])


def main():
    if sys.argv[1:] == ["--pin"]:
        apply(json.loads(os.environ["RELEASE_PLAN"]))
        return
    entries = plan(os.environ.get("PUBLISH_COMPONENTS", "").split())
    print("plan=" + json.dumps(entries))
    for entry in entries:
        print(f"{entry['tag']} -> {entry['image']} (new tag: {entry['reserve']})", file=sys.stderr)


if __name__ == "__main__":
    main()
