"""Regression tests for the operator release plan. No registry writes or Git tags."""

import io
import json
import os
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

from tools import component_release as release
from tools.ci_changes import CONFIG, MODULES

SCOPE = "network-latency-exporter"
MODULE = MODULES[SCOPE]
PREFIX = SCOPE + "/v"


class RegisteredChartTests(unittest.TestCase):
    def test_exporter_chart_and_image(self):
        chart = Path(__file__).resolve().parents[1] / "charts/qubership-monitoring-operator/charts"
        path = chart / "networkLatencyExporter/templates/_helpers.tpl"
        self.assertEqual(release.helper(MODULE), path)
        version = release.pin(MODULE)
        expected = f'"ghcr.io/netcracker/qubership-network-latency-exporter:{version}"'
        self.assertIn(expected, path.read_text(encoding="utf-8"))


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        directory = TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.charts = Path(directory.name)
        charts = patch.object(release, "CHARTS", self.charts)
        charts.start()
        self.addCleanup(charts.stop)
        self.path = self.charts / "networkLatencyExporter/templates/_helpers.tpl"
        self.path.parent.mkdir(parents=True)
        self.original = ('{{ if .Values.image }}{{ .Values.image }}{{ else }}"'
                         'ghcr.io/netcracker/qubership-network-latency-exporter:2.9.0"{{ end }}')
        self.path.write_text(self.original, encoding="utf-8")

    def test_operator_only(self):
        self.assertEqual(release.plan([]), [])
        with self.assertRaises(ValueError):
            release.plan(["typo"])

    @patch("tools.component_release.registry_tags", return_value=[])
    @patch("subprocess.check_output", return_value="")
    def test_multiple_components_have_independent_versions(self, _git, _registry):
        other = dict(MODULE, scope="second", name="second-exporter", operatorChart="secondExporter")
        path = self.charts / "secondExporter/templates/_helpers.tpl"
        path.parent.mkdir(parents=True)
        path.write_text('"ghcr.io/netcracker/second-exporter:1.0.4"', encoding="utf-8")
        with patch.dict(MODULES, {"second": other}):
            entries = release.plan([SCOPE, "second"])
            self.assertEqual({e["scope"]: e["version"] for e in entries}, {SCOPE: "2.9.1", "second": "1.0.5"})
            self.assertEqual({e["scope"]: e["image"] for e in entries}, {
                SCOPE: "ghcr.io/netcracker/qubership-network-latency-exporter:2.9.1",
                "second": "ghcr.io/netcracker/second-exporter:1.0.5",
            })
            release.apply(entries)
            self.assertEqual(release.pin(other), "1.0.5")
            self.assertEqual(release.pin(MODULE), "2.9.1")

    def test_first_release_respects_registry_and_other_branches(self):
        item = release.plan_component(MODULE, [], [PREFIX + "2.10.2", "v99.0.0"],
                                      ["2.10.3", "2.10.4-rc.1", "main", "latest"])
        self.assertEqual(item["tag"], PREFIX + "2.10.4")
        self.assertTrue(item["reserve"])
        self.assertEqual(self.path.read_text(), self.original)
        self.assertEqual(release.plan_component(MODULE, [], [], [])["version"], "2.9.1")

    @patch("subprocess.check_output")
    def test_same_build_inputs_reuse_latest_reachable_version(self, output):
        tags = [PREFIX + "2.9.9", PREFIX + "2.10.0"]
        output.side_effect = [json.dumps(CONFIG), b"components/network-latency-exporter/docs/new.md\0"]
        item = release.plan_component(MODULE, tags, tags + [PREFIX + "3.0.0"], ["3.0.0"])
        self.assertFalse(item["reserve"])
        self.assertEqual(item["version"], "2.10.0")
        self.assertIn("refs/tags/" + PREFIX + "2.10.0", output.call_args.args[0])
        release.apply([item])
        self.assertEqual(self.path.read_text(), self.original.replace("2.9.0", "2.10.0"))

    @patch("subprocess.check_output")
    def test_changed_sources_or_build_settings_bump_patch(self, output):
        tags = [PREFIX + "2.9.1"]
        output.side_effect = [json.dumps(CONFIG), b"components/network-latency-exporter/pkg/collector.go\0",
                              json.dumps(dict(CONFIG, platforms="linux/other"))]
        for _ in range(2):
            item = release.plan_component(MODULE, tags, tags, ["2.9.1"])
            self.assertEqual(item["image"], "ghcr.io/netcracker/qubership-network-latency-exporter:2.9.2")
            self.assertTrue(item["reserve"])

    @patch("tools.component_release.component_is_current", return_value=True)
    def test_block_downgrade(self, _current):
        with self.assertRaises(ValueError):
            release.plan_component(MODULE, [PREFIX + "1.0.0"], [], [])

    def test_reject_unsafe_or_ambiguous_pins(self):
        with self.assertRaises(ValueError):
            release.helper(dict(MODULE, operatorChart="../outside"))
        with self.assertRaises(ValueError):
            release.pin(MODULE, "latest")
        for content in ["", self.original * 2]:
            self.path.write_text(content, encoding="utf-8")
            with self.assertRaises(ValueError):
                release.pin(MODULE, "2.9.1")

    @patch.dict(os.environ, PUBLISH_COMPONENTS=SCOPE)
    @patch("subprocess.check_output", side_effect=["", "", "2.9.7\n"])
    def test_plan_and_pin_commands(self, output):
        stream = io.StringIO()
        with patch("sys.argv", ["plan"]), redirect_stdout(stream), redirect_stderr(io.StringIO()):
            release.main()
        self.assertEqual(output.call_args.args[0][:3], ["gh", "api", "--paginate"])
        self.assertEqual(self.path.read_text(), self.original)
        plan = stream.getvalue().strip().removeprefix("plan=")
        with patch.dict(os.environ, RELEASE_PLAN=plan), patch("sys.argv", ["plan", "--pin"]):
            release.main()
        self.assertEqual(release.pin(MODULE), "2.9.8")
