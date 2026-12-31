"""Regression tests for the three required CI gates."""

import io
import json
import os
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

from tools.ci_changes import (
    ALL,
    MODULES,
    checks,
    component_is_current,
    component_publications,
    images,
    load_config,
    main,
    matrices,
    release_images,
    select,
)

BASE = "a" * 40
HEAD = "b" * 40
NLE = "network-latency-exporter"
COMPONENT = "components/" + NLE


class ChangeTests(unittest.TestCase):
    def test_scopes(self):
        for path, expected in {
            f"{COMPONENT}/cmd/main.go": {NLE},
            f"{COMPONENT}/Dockerfile": {NLE},
            f"{COMPONENT}/go.sum": {NLE},
            "charts/qubership-monitoring-operator/charts/networkLatencyExporter/values.yaml": {"charts", "transfer"},
            "controllers/utils/labels.go": {"operator", "go", "charts"},
            "cmd/operator/main.go": {"operator", "go"},
            "docs/installation.md": {"transfer"},
            "docs/examples/deploy-parameters/example.yaml": {"charts", "transfer"},
            f"{COMPONENT}/docs/metrics.md": set(),
            ".github/workflows/build.yaml": ALL,
            "Makefile": ALL,
            "unknown": ALL,
        }.items():
            with self.subTest(path=path):
                self.assertEqual(checks(path), expected)

    @patch("tools.ci_changes.subprocess.run")
    def test_move_between_projects(self, run):
        run.return_value.returncode = 0
        run.return_value.stdout = b"cmd/old.go\0" + COMPONENT.encode() + b"/cmd/new\nfile.go\0"
        event = {"pull_request": {"base": {"sha": BASE}, "head": {"sha": HEAD}}}
        selected, publish, integration = select("pull_request", event)
        self.assertFalse(publish)
        self.assertTrue(integration)
        self.assertIn("--no-renames", run.call_args.args[0])
        self.assertIn(f"{BASE}...{HEAD}", run.call_args.args[0])
        self.assertEqual(selected, {"go", "operator", NLE})

    @patch("tools.ci_changes.subprocess.run")
    def test_unavailable_push_base(self, run):
        run.return_value.returncode = 128
        event = {"ref": "refs/heads/topic", "before": BASE, "after": HEAD}
        self.assertEqual(select("push", event), (ALL, set(), False))
        self.assertIn(f"{BASE}..{HEAD}", run.call_args.args[0])

    @patch("tools.ci_changes.subprocess.run")
    def test_integration_paths(self, run):
        run.return_value.returncode = 0
        event = {"ref": "refs/heads/main", "before": BASE, "after": HEAD}
        for path, expected in {
            ".github/workflows/integration-tests.yaml": True,
            ".github/expected-vm-cr-statuses.json": True,
            "charts/stack/values.yaml": True,
            "test/robot-tests/Dockerfile": True,
            f"{COMPONENT}/cmd/main.go": False,
            "tools/ci_changes.py": False,
            "controllers/utils/labels.go": True,
        }.items():
            run.return_value.stdout = path.encode() + b"\0"
            self.assertEqual(select("push", event)[2], expected, path)
        event["ref"] = "refs/heads/topic"
        self.assertFalse(select("push", event)[2])

    def test_images(self):
        config = load_config()
        self.assertEqual(images(config, {"charts"}), [])
        self.assertEqual([item["context"] for item in images(config, {NLE})], [COMPONENT])
        self.assertEqual([item["file"] for item in images(config, {"transfer"})], ["docker-transfer/Dockerfile"])
        self.assertEqual(len(images(config, ALL)), 4 + len(MODULES))
        self.assertEqual(config["platforms"], "linux/amd64,linux/arm64")

    def test_reject_invalid_image_config(self):
        for changes in [
            {"file": f"{COMPONENT}/Dockerfile"},
            {"context": COMPONENT},
            {"file": "cmd/operator/Dockerfile "},
            {"name": "qubership-monitoring-transfer"},
            {"release": "false"},
        ]:
            config = load_config()
            config["components"][0].update(changes)
            with self.subTest(changes=changes), patch.object(Path, "read_bytes", return_value=json.dumps(config)):
                with self.assertRaises(ValueError):
                    load_config()

    def test_reject_invalid_component_config(self):
        for changes in [
            {"scope": "go"},
            {"release": True},
            {"sonar": "invalid-key"},
            {"integration": "test/component/other.py"},
            {"file": "cmd/operator/Dockerfile"},
        ]:
            config = load_config()
            component = next(item for item in config["components"] if item["scope"] == NLE)
            component.update(changes)
            with self.subTest(changes=changes), patch.object(Path, "read_bytes", return_value=json.dumps(config)):
                with self.assertRaises(ValueError):
                    load_config()

    def test_manual_stack_publication(self):
        stack = {"qubership-monitoring-operator", "qubership-monitoring-transfer",
                 "qubership-monitoring-int-tests", "qubership-etcd-certs-to-secret"}
        with TemporaryDirectory() as directory:
            event = Path(directory) / "event.json"
            for ref, dry_run, allowed in [
                ("refs/heads/main", "false", True),
                ("refs/tags/v1.2.3", False, True),
                ("refs/heads/main", "true", False),
                ("refs/heads/main", None, False),
                ("refs/heads/topic", "false", False),
                ("refs/tags/network-latency-exporter/v1.2.3", "false", False),
                ("refs/tags/vendor/v1.2.3", "false", False),
            ]:
                inputs = {} if dry_run is None else {"dry-run": dry_run}
                event.write_text(json.dumps({"ref": "main", "inputs": inputs}))
                env = {"GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_EVENT_PATH": str(event),
                       "GITHUB_REF": ref, "GITHUB_ACTOR": "dev", "PUBLISH_COMPONENTS": NLE}
                output = io.StringIO()
                with self.subTest(ref=ref, dry_run=dry_run), patch.dict(os.environ, env), \
                        patch("sys.argv", ["ci_changes.py"]), redirect_stdout(output):
                    main()
                    values = dict(line.split("=", 1) for line in output.getvalue().splitlines())
                    self.assertEqual({i["name"] for i in json.loads(values["publish"])}, stack if allowed else set())
                    self.assertEqual(json.loads(values["component_publish"]), [])
                    self.assertIn(NLE, {i["scope"] for i in json.loads(values["images"])})

    def test_manual_release_is_a_subset_of_automatic_publication(self):
        config = load_config()
        release = release_images(config)
        self.assertEqual([item["name"] for item in release], [
            "qubership-monitoring-operator", "qubership-monitoring-transfer", "qubership-monitoring-int-tests",
        ])
        self.assertTrue(all(set(item) == {"name", "context", "file"} for item in release))
        _, publish, integration = select("push", {"ref": "refs/tags/v1.0.0"})
        self.assertTrue(integration)
        self.assertEqual({item["name"] for item in images(config, publish)},
                         {item["name"] for item in release} | {"qubership-etcd-certs-to-secret"})

    @patch("tools.ci_changes.subprocess.run")
    def test_ci_outputs(self, run):
        run.return_value.returncode = 0
        with TemporaryDirectory() as directory:
            event = Path(directory) / "event.json"
            event.write_text(json.dumps({"ref": "refs/heads/main", "before": BASE, "after": HEAD}))
            for actor, paths, builds, published in [
                ("dev", [f"{COMPONENT}/go.sum"], {NLE}, set()),
                ("dev", ["cmd/operator/main.go", f"{COMPONENT}/go.sum"], {NLE}, {"operator"}),
                ("renovate[bot]", [f"{COMPONENT}/go.sum"], {NLE}, set()),
                ("renovate[bot]", ["go.mod"], {"operator"}, set()),
                ("dependabot[bot]", ["go.sum"], {"operator"}, set()),
                ("dev", ["docs/installation.md"], set(), {"transfer"}),
                ("dev", ["README.md"], set(), set()),
            ]:
                run.return_value.stdout = "\0".join(paths).encode() + b"\0"
                env = {"GITHUB_EVENT_NAME": "push", "GITHUB_EVENT_PATH": str(event),
                       "GITHUB_ACTOR": actor, "PUBLISH_COMPONENTS": NLE}
                output = io.StringIO()
                with self.subTest(actor=actor, paths=paths), patch.dict(os.environ, env), \
                        patch("sys.argv", ["ci_changes.py"]), redirect_stdout(output):
                    main()
                    values = dict(line.split("=", 1) for line in output.getvalue().splitlines())
                    self.assertEqual({i["scope"] for i in json.loads(values["images"])}, builds)
                    self.assertEqual({i["scope"] for i in json.loads(values["publish"])}, published)
                    self.assertEqual(bool(json.loads(values["modules"])), NLE in builds)
                    expected = [NLE] if actor == "dev" and NLE in builds else []
                    self.assertEqual([i["scope"] for i in json.loads(values["component_publish"])], expected)

    @patch("tools.ci_changes.subprocess.run")
    def test_publication_is_separate_from_validation(self, run):
        run.return_value.returncode = 0
        event = {"ref": "refs/heads/main", "before": BASE, "after": HEAD}
        for path, expected in {
            ".github/workflows/link-checker.yaml": set(),
            "docs/installation.md": {"transfer"},
            "charts/stack/values.yaml": {"transfer"},
            f"{COMPONENT}/go.mod": {NLE},
            "unknown": set(),
            "cmd/operator/main.go": {"operator"},
        }.items():
            with self.subTest(path=path):
                run.return_value.stdout = path.encode() + b"\0"
                self.assertEqual(select("push", event)[1], expected)
        event["ref"] = "refs/heads/topic"
        self.assertFalse(select("push", event)[1])
        self.assertEqual(select("workflow_dispatch", {}), (ALL, set(), False))
        release = {"release": {"tag_name": "v1.0.0"}}
        self.assertEqual(select("release", release)[1], {"operator", "transfer"})
        release["release"]["tag_name"] = "network-latency-exporter/v1.0.0"
        self.assertFalse(select("release", release)[1])
        release["release"]["tag_name"] = "version-exporter/v1.0.0"
        self.assertEqual(select("release", release), (set(), set(), False))

    @patch("tools.ci_changes.subprocess.check_output")
    @patch("tools.ci_changes.subprocess.run")
    def test_registry_changes_replace_stale_publications(self, run, output):
        run.return_value.returncode = 0
        run.return_value.stdout = b".github/docker-release-config.json\0"
        event = {"ref": "refs/heads/main", "before": BASE, "after": HEAD}
        output.return_value = json.dumps({"components": [{"name": "legacy"}], "platforms": load_config()["platforms"]})
        self.assertIn(NLE, select("push", event)[1])
        for field in ("platforms", "file", "name", "context", "description"):
            config = load_config()
            previous = next(item for item in config["components"] if item["scope"] == NLE)
            if field == "platforms":
                config[field] = "linux/amd64"
            else:
                previous[field] = "old"
            output.side_effect = [json.dumps(config), json.dumps(config), b""]
            with self.subTest(field=field):
                published = select("push", event)[1]
                self.assertEqual(NLE in published, field != "description")
                self.assertEqual(component_is_current(NLE), NLE not in published)

    def test_scoped_component_release(self):
        ref = {"ref": f"refs/tags/{NLE}/v2.11.1"}
        selected, publish, integration = select("push", ref)
        self.assertEqual(selected, {NLE})
        self.assertEqual(publish, {NLE})
        self.assertFalse(integration)
        self.assertEqual(component_publications("push", ref, publish, []), [])
        release = component_publications("push", ref, publish, [NLE])
        self.assertEqual([(i["name"], i["version"]) for i in release], [("qubership-" + NLE, "2.11.1")])
        for tag in ["unknown/v1.0.0", NLE + "/v01.0.0", NLE + "/v1.0", NLE + "/v2.0.0/other"]:
            with self.assertRaises(ValueError):
                select("push", {"ref": "refs/tags/" + tag})

    def test_publication_requires_opt_in_and_matching_ref(self):
        for event, ref in [("pull_request", ""), ("workflow_dispatch", ""), ("push", "refs/heads/topic"),
                           ("push", "refs/tags/v1.0.0"), ("push", "refs/tags/other/v1.0.0")]:
            self.assertEqual(component_publications(event, {"ref": ref}, ALL, [NLE]), [])
        payload = {"ref": "refs/heads/main"}
        self.assertEqual(component_publications("push", payload, {"go"}, [NLE]), [])
        self.assertEqual(component_publications("push", payload, ALL, [NLE])[0]["version"], "main")

    @patch("tools.ci_changes.subprocess.run")
    def test_no_component_push_on_fallback_or_shared_changes(self, run):
        payload = {"ref": "refs/heads/main", "before": BASE, "after": HEAD}
        for code, paths in [(128, b""), (0, b""), (0, b"unknown\0"), (0, b".github/workflows/build.yaml\0")]:
            run.return_value.returncode, run.return_value.stdout = code, paths
            selected, candidates, _ = select("push", payload)
            self.assertIn(NLE, selected)
            self.assertEqual(component_publications("push", payload, candidates, [NLE]), [])
        payload.update(ref=f"refs/tags/{NLE}/v2.11.1", deleted=True)
        self.assertEqual(select("push", payload), (set(), set(), False))

    def test_component_matrices(self):
        module = MODULES[NLE]
        cases = [dict(module, scenario=case) for case in ("install", "migration")]
        self.assertEqual(matrices({NLE}), {"modules": [module], "component_tests": cases})
        self.assertFalse(matrices({"transfer"})["component_tests"])

    def test_second_module_is_selected_independently(self):
        other = dict(MODULES[NLE], scope="version-exporter", name="qubership-version-exporter",
                     context="components/version-exporter", integration="test/component/version-exporter.py")
        nle = MODULES[NLE]
        for modules in ([nle, other], [other, nle]):
            registry = {m["scope"]: m for m in modules}
            with self.subTest(order=list(registry)), patch.dict(MODULES, registry, clear=True):
                shared = [dict(m, scenario="install") for m in modules] + [dict(nle, scenario="migration")]
                for scope in ("go", "charts"):
                    self.assertCountEqual(matrices({scope})["component_tests"], shared)
                self.assertEqual(matrices({NLE})["component_tests"], [
                    dict(nle, scenario="install"), dict(nle, scenario="migration"),
                ])
                selected = checks("components/version-exporter/cmd/main.go")
                self.assertEqual(matrices(selected)["modules"], [other])
                self.assertEqual(matrices(selected)["component_tests"], [dict(other, scenario="install")])

        with patch.dict(MODULES, {"version-exporter": other}):
            ref = {"ref": "refs/tags/version-exporter/v1.2.3"}
            selected, publish, _ = select("push", ref)
            self.assertEqual(matrices(selected)["modules"], [other])
            self.assertFalse(component_publications("push", ref, publish, [NLE]))
            self.assertEqual(component_publications("push", ref, publish, list(MODULES)),
                             [dict(other, version="1.2.3")])

    @patch("tools.ci_changes.subprocess.check_output")
    def test_follow_up_push_only_supersedes_changed_build_inputs(self, output):
        config = load_config()
        config["components"].reverse()
        module = next(item for item in config["components"] if item["scope"] == NLE)
        module["sonar"] = "NEW_SONAR_PROJECT_KEY"
        for path, current in [
            ("README.md", True), ("docs/metrics.md", True),
            ("cmd/main.go", False), ("Dockerfile", False), ("go.sum", False),
        ]:
            with self.subTest(path=path):
                output.side_effect = [json.dumps(config), f"{COMPONENT}/{path}\0".encode()]
                self.assertEqual(component_is_current(NLE), current)
        module["name"] = "renamed-package"
        output.side_effect = [json.dumps(config)]
        self.assertFalse(component_is_current(NLE))
        config["components"] = [c for c in config["components"] if c["scope"] != NLE]
        output.side_effect = [json.dumps(config)]
        self.assertFalse(component_is_current(NLE))

    @patch("tools.ci_changes.subprocess.run")
    def test_only_skip_branch_push_covered_by_matching_pr(self, run):
        run.return_value.returncode = 0
        run.return_value.stdout = f"{COMPONENT}/cmd/main.go\0".encode()
        event = {"ref": "refs/heads/topic", "before": BASE, "after": HEAD}
        self.assertEqual(select("push", event, HEAD), (set(), set(), False))
        run.assert_not_called()
        for sha in ["", "old"]:
            self.assertEqual(select("push", event, sha)[0], {NLE})
        event["ref"] = "refs/heads/main"
        self.assertEqual(select("push", event, HEAD)[1], {NLE})
        pr = {"pull_request": {"base": {"sha": BASE}, "head": {"sha": HEAD}}}
        self.assertEqual(select("pull_request", pr, HEAD)[0], {NLE})

    @patch("tools.ci_changes.subprocess.run")
    def test_invalid_revision_never_reaches_git(self, run):
        for invalid in ("--help", "HEAD", "0" * 39, "a" * 39 + "!", "1" * 41):
            with self.subTest(invalid=invalid), self.assertRaises(ValueError):
                select("push", {"ref": "refs/heads/main", "before": invalid, "after": HEAD})
        run.assert_not_called()
