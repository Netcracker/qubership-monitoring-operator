# Independent Go components

Each component has its own Go module, Dockerfile and standalone Helm chart. The operator chart selects
a published image. Changing the component source does not change the default image in existing installations.

## Register a component

Add an entry to [the image registry](../.github/docker-release-config.json). Use the existing
`network-latency-exporter` entry as an example.

| Field | Meaning |
| ----- | ------- |
| `scope` | Directory name under `components/` and prefix for component Git tags |
| `context` | Go module and Docker build context, `components/<scope>` |
| `file` | Repository-relative Dockerfile path within that context |
| `name` | Existing GHCR package name under `ghcr.io/netcracker/` |
| `chart` | Standalone chart directory relative to the module |
| `sonar` | Name of the GitHub variable holding the component's Sonar project key |
| `integration` | Optional script `test/component/<scope>.py` receiving the operator and component image names |
| `operatorChart` | Operator subchart directory containing the default image in its templates helper |
| `release` | Set to `false` to keep independent component versions outside the operator image matrix |

The shared jobs run Go tests with coverage, lint, optional Sonar analysis, Helm checks and multi-platform builds.
Use `python3 tools/ci_changes.py --all` to inspect the component matrices and
`python3 -m unittest tools.test_ci_changes` to verify selection. Component-specific controller code,
chart values, API tests and integration assertions still belong to the component's implementation.

## Integration tests

An open pull request covers a branch push only when its head SHA matches the push.
If the lookup fails, branch checks still run. Pushes to main and release tags are always evaluated.
The shared license workflow is supplemented by a scan of the root and component Go modules with the same
`.wwhrd.yml` policy until the shared workflow supports multiple modules.

Changes to a module run its integration script. Changes to operator Go code or stack charts run all registered
component integration scripts. Standalone chart changes run only the corresponding chart checks.
The Kind job builds both local images from the same checkout and loads them into the test cluster.
It never pushes those images. The separate Robot suite reads the installation state from PlatformMonitoring.

The Network Latency Exporter test uses a disposable namespace and a temporary node list/watch grant.
It checks image selection, ownership, DaemonSet readiness, Service repair and cleanup.
It derives a Prometheus scrape configuration from the deployed ServiceMonitor and Service and queries
a real Prometheus instance for the exporter's build metric and target health.
It does not test the Prometheus Operator's discovery loop. A single-node cluster has no peer for node latency probes.

## Hand over publication

1. Confirm that the existing GHCR package grants this repository **Write** under **Manage Actions access**.
   Protect the `<scope>/v*` tag pattern so only release maintainers can create component releases.
2. Stop the old publisher for the same package before enabling the new one. Keep the existing package and versions.
3. Add the scope to the space-separated GitHub Actions repository variable `PUBLISH_COMPONENTS`.
   An unset or empty variable disables all component publication. For the first component use
   `network-latency-exporter`.
4. A push to `main` that changes the module updates `:main` and `:latest` together.
   A later change to documentation or the standalone chart does not cancel that publication.
   Versioned component releases leave both moving tags untouched. To release a version,
   push a new tag of the form `network-latency-exporter/vX.Y.Z` on a reviewed commit.
   The workflow checks the existing package, publishes `ghcr.io/netcracker/qubership-network-latency-exporter:X.Y.Z`
   and creates a GitHub release for the existing tag without marking it as the latest operator release.
   Pushing an operator tag alone does not publish components.
5. Run **Monitoring Operator Release** as described below. An explicit `networkLatencyExporter.image`
   continues to override the default.

To suspend publishing, remove the scope from the variable and check for in-flight runs before resuming the old
publisher. If creating the GitHub release fails after the image is published, verify the existing image's revision
and finish the release for that tag without rebuilding or overwriting it.

## Release the stack in one run

Run **Monitoring Operator Release** on `main` or a trusted `release/*` branch. Supply the chart version
and operator app version. Keep **dry-run** selected to preview component versions without writing tags,
images or releases. Clear it to run the release. The existing operator draft review step is unchanged.

Only components listed in `PUBLISH_COMPONENTS` participate. With an empty variable the workflow keeps
the existing pins. The workflow token needs permission to push the chart commit and create the protected
operator and component tags. The component package must grant the repository read and write access.

- The workflow compares the selected commit with the highest stable component tag in its history.
  Source, dependency, Dockerfile, build context and platform changes trigger a new patch.
  Documentation and standalone chart edits alone do not rebuild the image.
- The first automatic release establishes a baseline. New versions increment the highest patch for the
  highest stable major/minor found in the chart pin, component tags across branches and GHCR.
  For a minor or major bump, release the component independently first. The stack reuses that version
  when the inputs match. A release branch never imports newer code from another branch.
- The workflow reserves a scoped tag, publishes a versioned image when needed and checks its revision.
  It runs the registered Kind integration test against the selected image, including on reuse.
  The test script needs a sibling YAML file with the same base name that enables its operator subchart.
  The workflow checks the rendered PlatformMonitoring image before applying test overrides.
  The component release is marked as a separate release without changing the latest operator release.
- Once all enabled components pass, the workflow commits the selected image pins with the chart versions.
  It pushes the operator commit and tag atomically. Operator builds and release archives use this tag.
  A concurrent branch update stops the push. Start a new run from the updated branch.

If the workflow stops after reserving a component tag, retry the same run at the same commit.
An existing image must match the tagged revision. If another commit owns an incomplete release,
finish that release first. Never move a published tag to a different commit.
