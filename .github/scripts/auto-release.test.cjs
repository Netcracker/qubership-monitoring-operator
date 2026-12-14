'use strict';

const assert = require('node:assert/strict');
const { test } = require('node:test');
const autoRelease = require('./auto-release.cjs');

const workflowId = 'docker-release.yaml';
const releasedSha = 'f7cb18b9b49d7a40fdac6147bea210471c845436';
const latestRelease = { tag_name: 'v0.89.0', published_at: '2024-01-31T12:00:00Z' };
const fixedAt = '2024-02-01T12:00:00Z';
const runtimeFix = {
  number: 1,
  fixed_at: fixedAt,
  security_advisory: { ghsa_id: 'GHSA-aaaa-bbbb-cccc', severity: 'high' },
  dependency: {
    scope: 'runtime',
    manifest_path: 'go.mod',
    package: { ecosystem: 'go', name: 'golang.org/x/net' },
  },
};
const imageFix = {
  number: 2,
  fixed_at: fixedAt,
  tool: { name: 'Trivy' },
  rule: { id: 'CVE-2023-44487', security_severity_level: 'high' },
  most_recent_instance: { category: 'qubership-monitoring-operator:main@linux/amd64' },
};
const publishedRun = {
  id: 42,
  head_branch: 'main',
  head_sha: releasedSha,
  status: 'completed',
  conclusion: 'success',
  display_title: 'Release 0.89.0',
  created_at: latestRelease.published_at,
};
const change = message => ({ parents: [{}], commit: { message } });

async function decide({
  now = new Date('2024-02-05T06:00:00Z'),
  release = latestRelease,
  commits = [change('fix: update monitoring defaults')],
  dependabotFixed = [],
  dependabotOpen = [],
  codeScanningFixed = [],
  tags = [],
  runs = [],
  nextRuns = runs,
  releaseByTag = { draft: false },
  dryRun = false,
} = {}) {
  const dispatches = [];
  const failures = [];
  let runReads = 0;
  const github = {
    paginate: async (method, params) => (await method(params)).data,
    rest: {
      actions: {
        listWorkflowRuns: async () => ({ data: runReads++ === 0 ? runs : nextRuns }),
        createWorkflowDispatch: async params => { dispatches.push(params); },
      },
      codeScanning: {
        listAlertsForRepo: async ({ state, ref }) => {
          assert.equal(state, 'fixed');
          assert.equal(ref, 'refs/heads/main');
          return { data: codeScanningFixed };
        },
      },
      dependabot: {
        listAlertsForRepo: async ({ state }) => ({ data: state === 'fixed' ? dependabotFixed : dependabotOpen }),
      },
      git: { listMatchingRefs: async () => ({ data: tags.map(ref => ({ ref })) }) },
      repos: {
        getContent: async ({ ref }) => {
          const version = ref === releasedSha ? '0.89.0' : '0.89.1';
          return { data: { content: Buffer.from(`appVersion: ${version}\n`).toString('base64') } };
        },
        getLatestRelease: async () => ({ data: release }),
        getReleaseByTag: async ({ tag }) => {
          assert.equal(tag, 'v0.89.0');
          if (releaseByTag === null) {
            throw Object.assign(new Error('Release not found'), { status: 404 });
          }
          return { data: releaseByTag };
        },
        compareCommitsWithBasehead: async () => ({ data: { ahead_by: commits.length, commits } }),
      },
    },
  };
  const summary = {
    addHeading() { return this; },
    addRaw() { return this; },
    addTable() { return this; },
    async write() {},
  };
  const decision = await autoRelease({
    github,
    core: { info() {}, setFailed: error => { failures.push(error); }, summary },
    context: { repo: { owner: 'Netcracker', repo: 'qubership-monitoring-operator' } },
    now,
    branch: 'main',
    workflowId,
    dryRun,
  });
  return { decision, dispatches, failures };
}

for (const [year, lastDay, previousMonday, nearestMonday] of [
  [2023, 28, 20, 27],
  [2024, 29, 19, 26],
]) {
  test('selects the nearest Monday for a January 31 release in ' + year, async () => {
    const evaluateMonday = async day => (await decide({
      release: { ...latestRelease, published_at: `${year}-01-31T12:00:00Z` },
      now: new Date(Date.UTC(year, 1, day, 6)),
      dryRun: true,
    })).decision;

    assert.deepEqual(await evaluateMonday(previousMonday), {
      release: false,
      reason: 'no security fixes, next monthly release is due around ' + year + '-02-' + lastDay,
      fixes: [],
    });
    assert.deepEqual(await evaluateMonday(nearestMonday), {
      release: true,
      reason: 'a month has passed since the latest release',
      fixes: [],
    });
  });
}

test('starts a release before the monthly threshold for a fixed shipped Dependabot alert', async () => {
  const { decision, dispatches, failures } = await decide({
    dependabotFixed: [runtimeFix],
    runs: [publishedRun],
  });
  assert.deepEqual(decision, {
    release: true,
    reason: 'security fixes since the latest release',
    fixes: [{ source: 'Dependabot', number: 1, severity: 'high', subject: 'golang.org/x/net (go.mod)', fixedAt }],
  });
  assert.deepEqual(dispatches, [{
    owner: 'Netcracker',
    repo: 'qubership-monitoring-operator',
    workflow_id: workflowId,
    ref: 'main',
    inputs: { 'dry-run': 'false' },
  }]);
  assert.deepEqual(failures, []);
});

test('counts a fixed Code Scanning alert in a dry run without dispatching', async () => {
  const { decision, dispatches } = await decide({ codeScanningFixed: [imageFix], dryRun: true });
  assert.deepEqual(decision, {
    release: true,
    reason: 'security fixes since the latest release',
    fixes: [{
      source: 'Trivy',
      number: 2,
      severity: 'high',
      subject: 'CVE-2023-44487 (qubership-monitoring-operator:main@linux/amd64)',
      fixedAt,
    }],
  });
  assert.deepEqual(dispatches, []);
});

test('skips an advisory that remains open for the same package in a shipped manifest', async () => {
  const openAlert = { ...runtimeFix, number: 3, fixed_at: null };
  const { decision, dispatches } = await decide({ dependabotFixed: [runtimeFix], dependabotOpen: [openAlert] });
  assert.deepEqual(decision, {
    release: false,
    reason: 'no security fixes, next monthly release is due around 2024-02-29',
    fixes: [],
  });
  assert.deepEqual(dispatches, []);
});

test('skips the monthly release when the branch only contains a version bump and its merge commit', async () => {
  const { decision, dispatches } = await decide({
    now: new Date('2024-03-04T06:00:00Z'),
    commits: [
      change('chore: bump version to 0.89.1'),
      { parents: [{}, {}], commit: { message: 'Merge the version bump pull request' } },
    ],
  });
  assert.equal(decision.release, false);
  assert.equal(decision.reason, 'main has no changes since v0.89.0');
  assert.deepEqual(dispatches, []);
});

test('skips while a release is running, even if the previous release on main failed', async () => {
  const { decision, dispatches, failures } = await decide({
    dependabotFixed: [runtimeFix],
    runs: [
      { ...publishedRun, id: 43, head_branch: 'release/0.89', status: 'in_progress', conclusion: null },
      { ...publishedRun, conclusion: 'failure' },
    ],
  });
  assert.equal(decision.release, false);
  assert.equal(decision.reason, 'a docker-release.yaml run is in progress');
  assert.deepEqual(dispatches, []);
  assert.deepEqual(failures, []);
});

test('fails the decision job when the last release on main failed', async () => {
  const { decision, dispatches, failures } = await decide({
    dependabotFixed: [runtimeFix],
    runs: [{ ...publishedRun, conclusion: 'failure' }],
  });
  assert.equal(decision.release, false);
  assert.equal(decision.reason, 'docker-release.yaml run 42 on main concluded failure');
  assert.deepEqual(dispatches, []);
  assert.equal(failures.length, 1);
  assert.match(failures[0], /Automatic releases are paused: docker-release\.yaml run 42 on main concluded failure/);
});

test('skips when the current appVersion already has a Git tag', async () => {
  const { decision, dispatches } = await decide({
    dependabotFixed: [runtimeFix],
    tags: ['refs/tags/v0.89.1'],
  });
  assert.equal(decision.release, false);
  assert.equal(decision.reason, 'v0.89.1 is already released; merge the version bump pull request');
  assert.deepEqual(dispatches, []);
});

for (const [label, releaseByTag] of [['still a draft', { draft: true }], ['unavailable', null]]) {
  test(`skips when the previous GitHub Release is ${label}`, async () => {
    const { decision, dispatches } = await decide({
      dependabotFixed: [runtimeFix],
      runs: [publishedRun],
      releaseByTag,
    });
    assert.equal(decision.release, false);
    assert.equal(decision.reason, 'publish the GitHub release for v0.89.0 before releasing again');
    assert.deepEqual(dispatches, []);
  });
}

test('skips when a release run starts while the decision is being made', async () => {
  const { decision, dispatches } = await decide({
    dependabotFixed: [runtimeFix],
    nextRuns: [{ ...publishedRun, status: 'in_progress', conclusion: null }],
  });
  assert.equal(decision.release, false);
  assert.equal(decision.reason, 'docker-release.yaml runs changed while deciding');
  assert.deepEqual(dispatches, []);
});
