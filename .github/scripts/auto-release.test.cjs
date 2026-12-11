'use strict';

const assert = require('node:assert/strict');
const { test } = require('node:test');
const autoRelease = require('./auto-release.cjs');

const emptyPage = async () => ({ data: [] });

for (const [year, lastDay, previousMonday, nearestMonday] of [
  [2023, 28, 20, 27],
  [2024, 29, 19, 26],
]) {
  test('selects the nearest Monday for a January 31 release in ' + year, async () => {
    const github = {
      paginate: async method => (await method()).data,
      rest: {
        actions: { listWorkflowRuns: emptyPage },
        codeScanning: { listAlertsForRepo: emptyPage },
        dependabot: { listAlertsForRepo: emptyPage },
        git: { listMatchingRefs: emptyPage },
        repos: {
          getContent: async () => ({ data: { content: Buffer.from('appVersion: 0.89.1\n').toString('base64') } }),
          getLatestRelease: async () => ({
            data: { tag_name: 'v0.89.0', published_at: year + '-01-31T12:00:00Z' },
          }),
          compareCommitsWithBasehead: async () => ({
            data: { ahead_by: 1, commits: [{ parents: [{}], commit: { message: 'fix: update monitoring defaults' } }] },
          }),
        },
      },
    };
    const summary = {
      addHeading() { return this; },
      addRaw() { return this; },
      addTable() { return this; },
      async write() {},
    };
    const decide = day => autoRelease({
      github,
      core: { info() {}, setFailed: assert.fail, summary },
      context: { repo: { owner: 'Netcracker', repo: 'qubership-monitoring-operator' } },
      now: new Date(Date.UTC(year, 1, day, 6)),
      branch: 'main',
      workflowId: 'docker-release.yaml',
      dryRun: true,
    });

    assert.deepEqual(await decide(previousMonday), {
      release: false,
      reason: 'no security fixes, next monthly release is due around ' + year + '-02-' + lastDay,
      fixes: [],
    });
    assert.deepEqual(await decide(nearestMonday), {
      release: true,
      reason: 'a month has passed since the latest release',
      fixes: [],
    });
  });
}
