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
const sourceFix = {
  number: 2,
  fixed_at: fixedAt,
  tool: { name: 'CodeQL' },
  rule: { id: 'go/path-injection', security_severity_level: 'high' },
  most_recent_instance: { category: '/language:go' },
};
const publishedRun = {
  id: 42,
  head_branch: 'main',
  head_sha: releasedSha,
  status: 'completed',
  conclusion: 'success',
  display_title: 'Release 0.89.0',
  created_at: latestRelease.published_at,
  updated_at: '2024-01-31T12:15:00Z',
  run_attempt: 1,
};
const change = message => ({ parents: [{}], commit: { message } });

async function decide({
  now = new Date('2024-02-05T06:00:00Z'),
  release = latestRelease,
  commits = [change('fix: update monitoring defaults')],
  aheadBy = commits.length,
  dependabotFixed = [],
  dependabotOpen = [],
  codeScanningFixed = [],
  tags = [],
  runs = [],
  nextRuns = runs,
  deferredRunIds = [],
  openDrafts = [],
  releaseByTag = { draft: false },
  commitsByTag = {},
  annotatedTags = {},
  versions = { main: '0.89.1', [releasedSha]: '0.89.0' },
  dryRun = false,
} = {}) {
  const dispatches = [];
  const failures = [];
  const summaryLines = [];
  const comparisons = [];
  let runReads = 0;
  const github = {
    paginate: async (method, params, map) => {
      const response = await method(params);
      return map ? map(response, () => {}) : response.data;
    },
    rest: {
      actions: {
        listWorkflowRuns: async () => ({ data: runReads++ === 0 ? runs : nextRuns }),
        listJobsForWorkflowRunAttempt: async ({ run_id, attempt_number }) => {
          assert.equal(attempt_number, runs.find(run => run.id === run_id).run_attempt);
          const jobs = [{ name: 'Release deferred', conclusion: deferredRunIds.includes(run_id) ? 'success' : 'skipped' }];
          return { data: { jobs } };
        },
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
      git: {
        listMatchingRefs: async () => ({ data: tags.map(ref => ({ ref })) }),
        getRef: async ({ ref }) => {
          const tag = ref.slice('tags/'.length);
          assert.ok(commitsByTag[tag], `Unexpected release ref ${ref}`);
          const object = annotatedTags[tag]
            ? { type: 'tag', sha: annotatedTags[tag].sha }
            : { type: 'commit', sha: commitsByTag[tag].sha };
          return { data: { object } };
        },
        getTag: async ({ tag_sha }) => {
          const tag = Object.values(annotatedTags).find(item => item.sha === tag_sha);
          assert.ok(tag, `Unexpected tag object ${tag_sha}`);
          return { data: tag };
        },
      },
      repos: {
        getContent: async ({ ref }) => {
          assert.ok(versions[ref], `Unexpected chart ref ${ref}`);
          const content = Buffer.from(`appVersion: ${versions[ref]}\n`).toString('base64');
          return { data: { content } };
        },
        getLatestRelease: async () => ({ data: release }),
        getCommit: async ({ ref }) => {
          assert.ok(commitsByTag[ref], `Unexpected release tag ${ref}`);
          return { data: commitsByTag[ref] };
        },
        listReleases: async () => ({ data: [release, ...openDrafts] }),
        getReleaseByTag: async ({ tag }) => {
          assert.equal(tag, 'v0.89.0');
          if (releaseByTag === null) {
            throw Object.assign(new Error('Release not found'), { status: 404 });
          }
          return { data: releaseByTag };
        },
        compareCommitsWithBasehead: async ({ basehead }) => {
          comparisons.push(basehead);
          return { data: { ahead_by: aheadBy, commits } };
        },
      },
    },
  };
  const summary = {
    addHeading() { return this; },
    addRaw(line) { summaryLines.push(line); return this; },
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
  return { decision, dispatches, failures, summaryLines, comparisons };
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
  const { decision, dispatches } = await decide({ codeScanningFixed: [sourceFix], dryRun: true });
  assert.deepEqual(decision, {
    release: true,
    reason: 'security fixes since the latest release',
    fixes: [{
      source: 'CodeQL',
      number: 2,
      severity: 'high',
      subject: 'go/path-injection (/language:go)',
      fixedAt,
    }],
  });
  assert.deepEqual(dispatches, []);
});

for (const [when, alertFixedAt] of [
  ['before the previous release', '2024-01-30T12:00:00Z'],
  ['at the previous release publication time', latestRelease.published_at],
]) {
  test(`does not release early for a CodeQL alert fixed ${when}`, async () => {
    const { decision, dispatches } = await decide({ codeScanningFixed: [{ ...sourceFix, fixed_at: alertFixedAt }] });
    assert.equal(decision.release, false);
    assert.deepEqual(decision.fixes, []);
    assert.deepEqual(dispatches, []);
  });
}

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

for (const dryRun of [false, true]) {
  test(`prepares the next version after a legacy published release (dry run: ${dryRun})`, async () => {
    const { decision, dispatches, failures } = await decide({
      tags: ['refs/tags/v0.89.0'],
      versions: { main: '0.89.0' },
      runs: [{ ...publishedRun, display_title: 'Prepare next release', conclusion: 'failure' }],
      dryRun,
    });
    assert.equal(decision.release, false);
    assert.match(decision.reason, /prepare the next version bump pull request/);
    assert.deepEqual(failures, []);
    assert.equal(dispatches.length, dryRun ? 0 : 1);
    if (!dryRun) {
      assert.deepEqual(dispatches[0].inputs, { 'dry-run': 'false', 'prepare-next': 'true' });
    }
  });
}

test('does not prepare another version when the current tag came from a successful main release', async () => {
  const { decision, dispatches } = await decide({
    tags: ['refs/tags/v0.89.0'],
    versions: { main: '0.89.0' },
    runs: [publishedRun],
  });
  assert.match(decision.reason, /merge the version bump pull request/);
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

for (const [label, alert] of [
  ['a fix that predates the release', { ...runtimeFix, fixed_at: '2024-01-30T12:00:00Z' }],
  ['a development dependency fix', { ...runtimeFix, dependency: { ...runtimeFix.dependency, scope: 'development' } }],
  ['a repository tooling fix', { ...runtimeFix, dependency: { ...runtimeFix.dependency, manifest_path: 'tools/go.mod' } }],
]) {
  test(`does not release early for ${label}`, async () => {
    const { decision, dispatches } = await decide({ dependabotFixed: [alert] });
    assert.equal(decision.release, false);
    assert.deepEqual(decision.fixes, []);
    assert.deepEqual(dispatches, []);
  });
}

test('does not release early when an image scan records a fix after the release', async () => {
  const { decision, dispatches } = await decide({
    codeScanningFixed: ['Grype', 'Trivy'].map(name => ({ ...sourceFix, tool: { name } })),
  });
  assert.equal(decision.release, false);
  assert.deepEqual(decision.fixes, []);
  assert.deepEqual(dispatches, []);
});

test('does not release early for a fixed Scorecard alert with a severity', async () => {
  const scorecardFix = { ...sourceFix, tool: { name: 'Scorecard' }, rule: {
    id: 'Branch-Protection', security_severity_level: 'high',
  } };
  const { decision, dispatches } = await decide({ codeScanningFixed: [scorecardFix] });
  assert.equal(decision.release, false);
  assert.deepEqual(decision.fixes, []);
  assert.deepEqual(dispatches, []);
});

test('skips dispatch while a maintenance release draft is open', async () => {
  const { decision, dispatches, failures } = await decide({
    dependabotFixed: [runtimeFix],
    openDrafts: [{ tag_name: 'v0.88.2', draft: true }],
  });
  assert.equal(decision.release, false);
  assert.equal(decision.reason, 'publish the existing GitHub release draft for v0.88.2 before releasing again');
  assert.deepEqual(dispatches, []);
  assert.deepEqual(failures, []);
});

test('ignores a release attempt deferred before publication when evaluating the next release', async () => {
  const { decision, dispatches, failures } = await decide({
    dependabotFixed: [runtimeFix],
    runs: [{ ...publishedRun, id: 43, created_at: '2024-02-02T12:00:00Z' }, publishedRun],
    deferredRunIds: [43],
  });
  assert.equal(decision.reason, 'security fixes since the latest release');
  assert.equal(dispatches.length, 1);
  assert.deepEqual(failures, []);
});

for (const version of ['0.89.0', '0.89.1']) {
  test(`a later successful retry clears the pause only for the same version (${version})`, async () => {
    const secondSha = '7be2c4d33c286908f8828bc9341bfd99e6fd2b4f';
    const { decision, dispatches, failures } = await decide({
      dependabotFixed: [runtimeFix],
      runs: [{
        ...publishedRun,
        id: 43,
        head_sha: secondSha,
        conclusion: 'failure',
        created_at: '2024-01-31T12:16:00Z',
        updated_at: '2024-01-31T12:17:00Z',
      }, { ...publishedRun, run_attempt: 2, updated_at: '2024-01-31T12:30:00Z' }],
      versions: { main: '0.89.1', [releasedSha]: '0.89.0', [secondSha]: version },
    });
    const recovered = version === '0.89.0';
    assert.equal(decision.release, recovered);
    assert.equal(dispatches.length, recovered ? 1 : 0);
    assert.equal(failures.length, recovered ? 0 : 1);
  });
}

test('reports the total and the inspected count when the comparison is truncated', async () => {
  const { decision, summaryLines } = await decide({
    now: new Date('2024-03-04T06:00:00Z'),
    aheadBy: 352,
    commits: Array.from({ length: 250 }, () => change('fix: update monitoring defaults')),
    dryRun: true,
  });
  assert.equal(decision.release, true);
  assert.ok(summaryLines.some(line => line.includes('352 total, 250 inspected, 250 excluding version bumps')));
});

const resumeSha = '7be2c4d33c286908f8828bc9341bfd99e6fd2b4f';
const resumeRun = {
  ...publishedRun,
  id: 43,
  head_sha: resumeSha,
  display_title: 'Resume v0.89.0',
  created_at: '2024-02-14T12:00:00Z',
  updated_at: '2024-02-14T12:15:00Z',
};
const resumeOptions = {
  commitsByTag: { 'v0.89.0': { sha: releasedSha, commit: { committer: { date: '2024-01-20T12:00:00Z' } } } },
  versions: { main: '0.89.1', [releasedSha]: '0.89.0', [resumeSha]: '0.89.0' },
  dryRun: true,
};

const deferredRun = { ...publishedRun, id: 41, created_at: '2024-01-22T12:00:00Z' };
const originalRun = { ...publishedRun, conclusion: 'failure' };

for (const [label, annotatedTags, earlierAttempts] of [
  ['an annotated tag', { 'v0.89.0': {
    sha: '071a8dca5dc01055ce6e08a75539a38ea7f631e5',
    message: 'Release run: 42\n\nRelease started at: 2024-01-31T12:00:00Z\n',
    object: { sha: releasedSha },
  } }, [{ ...originalRun, id: 40, created_at: '2024-01-21T12:00:00Z' }]],
  ['a legacy tag', {}, []],
]) {
  test(`a resumed release uses the tagging run date for ${label} after an earlier deferral`, async () => {
    const options = {
      ...resumeOptions,
      runs: [resumeRun, originalRun, deferredRun, ...earlierAttempts],
      deferredRunIds: [41],
      annotatedTags,
    };

    const early = await decide({ ...options, now: new Date('2024-02-19T06:00:00Z') });
    assert.deepEqual(early.comparisons, [`${releasedSha}...main`]);
    assert.equal(early.decision.release, false);
    assert.equal(early.decision.reason, 'no security fixes, next monthly release is due around 2024-02-29');

    const due = await decide({ ...options, now: new Date('2024-02-26T06:00:00Z') });
    assert.deepEqual(due.comparisons, [`${releasedSha}...main`]);
    assert.equal(due.decision.release, true);
    assert.equal(due.decision.reason, 'a month has passed since the latest release');
  });
}

test('a resumed legacy release uses the tagged commit date when the original run is missing', async () => {
  const { decision, comparisons } = await decide({
    ...resumeOptions,
    runs: [resumeRun],
    now: new Date('2024-02-19T06:00:00Z'),
  });
  assert.deepEqual(comparisons, [`${releasedSha}...main`]);
  assert.equal(decision.release, true);
  assert.equal(decision.reason, 'a month has passed since the latest release');
});

test('an active dry run does not block dispatching a due live release', async () => {
  const { decision, dispatches } = await decide({
    now: new Date('2024-02-26T06:00:00Z'),
    runs: [{ ...publishedRun, status: 'in_progress', conclusion: null, display_title: 'Release 0.89.1 (dry run)' }],
  });
  assert.equal(decision.release, true);
  assert.equal(decision.reason, 'a month has passed since the latest release');
  assert.equal(dispatches.length, 1);
  assert.deepEqual(dispatches[0].inputs, { 'dry-run': 'false' });
});
