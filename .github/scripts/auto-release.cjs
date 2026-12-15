'use strict';

const DAY = 24 * 3600 * 1000;
const RESUME_TITLE = /^Resume (v[0-9]+\.[0-9]+\.[0-9]+)$/;
const IMAGE_SCANNERS = new Set(['Grype', 'Trivy']);

/**
 * Decides whether to release, and starts the release workflow when it should.
 *
 * A release is due when a security fix has landed on the branch since the latest release, or on the weekly run
 * nearest to one month after it. Nothing is released while the branch has only version-bump commits since the
 * release, or while a run of the release workflow is not completed. The latest release is the newest successful run
 * of the release workflow on the branch, or the latest GitHub release when the branch has no such run. The draft from
 * a successful run must also be published before the next release. Dry runs of the
 * release workflow publish nothing, so they do not count as runs. Nothing is released while the tag of the branch's
 * Chart.yaml appVersion exists, because the version bump pull request of the latest release is not merged yet.
 *
 * A failed release pauses automation until a release succeeds or a later attempt recovers the same version. Runs
 * deferred before publishing, including duplicate requests for a complete release, do not count as releases.
 * The runs are read again right before dispatch, and any change since the first read skips the release.
 *
 * @param {object} args
 * @param {object} args.github the Octokit client of actions/github-script
 * @param {object} args.context the workflow context of actions/github-script
 * @param {object} args.core the @actions/core module of actions/github-script
 * @param {Date} args.now the time of this run
 * @param {string} args.branch the branch to release from
 * @param {string} args.workflowId the file name of the release workflow
 * @param {boolean} args.dryRun reports the decision without starting the release workflow
 * @returns {Promise<{release: boolean, reason: string, fixes: object[]}>} the decision and the alerts it counted
 */
module.exports = async function autoRelease({ github, context, core, now, branch, workflowId, dryRun }) {
  const { owner, repo } = context.repo;

  const runs = await releaseRuns({ github, owner, repo, workflowId });
  const releaseRunning = runs.some(r => r.status !== 'completed');
  let lastCompleted;
  let releaseRun;
  for (const run of runs) {
    if (run.status !== 'completed' || run.head_branch !== branch) {
      continue;
    }
    if (run.conclusion === 'success') {
      if (await isDeferredRun(github, owner, repo, run)) {
        continue;
      }
      releaseRun = run;
    }
    lastCompleted ??= run;
    if (releaseRun) {
      break;
    }
  }
  // A running release run may be the re-run of a failed one, so it waits rather than fails
  let failedRun = !releaseRunning && lastCompleted && lastCompleted.conclusion !== 'success'
    ? lastCompleted
    : undefined;
  const resumeTag = RESUME_TITLE.exec(releaseRun?.display_title ?? '')?.[1];
  if (failedRun && releaseRun && Date.parse(releaseRun.updated_at) > Date.parse(failedRun.updated_at)) {
    const failedTag = RESUME_TITLE.exec(failedRun.display_title)?.[1]
      ?? `v${await appVersionAt({ github, owner, repo, ref: failedRun.head_sha })}`;
    const recoveredTag = resumeTag ?? `v${await appVersionAt({ github, owner, repo, ref: releaseRun.head_sha })}`;
    if (failedTag === recoveredTag) {
      failedRun = undefined;
    }
  }

  const appVersion = await appVersionAt({ github, owner, repo, ref: branch });
  const { data: tags } = await github.rest.git.listMatchingRefs({ owner, repo, ref: `tags/v${appVersion}` });
  const tagged = tags.some(t => t.ref === `refs/tags/v${appVersion}`);

  // The first run uses the source commit it was dispatched on. A resume can run from a newer workflow commit,
  // so recover the source and timestamp from the original tag.
  const resumedCommit = resumeTag
    ? (await github.rest.repos.getCommit({ owner, repo, ref: resumeTag })).data
    : undefined;
  const latest = releaseRun ? undefined : (await github.rest.repos.getLatestRelease({ owner, repo })).data;
  const releaseDate = resumedCommit ? await resumedReleaseDate({ github, owner, repo, branch, resumeTag, resumedCommit, runs })
    : releaseRun ? releaseRun.created_at : latest.published_at;
  const releasedAt = new Date(releaseDate);
  const releasedCommit = resumedCommit?.sha ?? releaseRun?.head_sha ?? latest.tag_name;
  const releaseSource = resumedCommit
    ? `${resumeTag} at ${releasedCommit}, restored by ${workflowId} run ${releaseRun.id}`
    : releaseRun
      ? `${workflowId} run ${releaseRun.id} created at ${releaseRun.created_at} on ${releasedCommit}`
      : `${latest.tag_name}, published at ${latest.published_at}`;
  core.info(`Latest release: ${releaseSource}`);

  // The release workflow commits or opens pull requests for "chore: bump version to x.y.z", so those alone are no
  // change. A merge commit brings no change of its own: the commits it merges are listed separately.
  const { data: comparison } = await github.rest.repos.compareCommitsWithBasehead({
    owner, repo, basehead: `${releasedCommit}...${branch}`,
  });
  const changes = comparison.commits.filter(c => c.parents.length < 2
    && !c.commit.message.startsWith('chore: bump version to '));
  const hasChanges = changes.length > 0 || comparison.ahead_by > comparison.commits.length;
  const commitSummary = `Commits since ${releasedCommit}: ${comparison.ahead_by} total, `
    + `${comparison.commits.length} inspected, ${changes.length} excluding version bumps and merges among inspected commits.`;
  core.info(commitSummary);

  const fixes = [
    ...await dependabotFixes({ github, owner, repo, releasedAt }),
    ...await codeScanningFixes({ github, owner, repo, branch, releasedAt }),
  ];

  // A weekly run falls at most 3.5 days from the anniversary. Waiting for the first run after it instead would
  // stretch the interval towards five weeks.
  const anniversary = new Date(releasedAt);
  anniversary.setUTCMonth(anniversary.getUTCMonth() + 2, 0);
  anniversary.setUTCDate(Math.min(releasedAt.getUTCDate(), anniversary.getUTCDate()));
  const monthElapsed = now.getTime() >= anniversary.getTime() - 3.5 * DAY;

  let release = false;
  let prepareNext = false;
  let reason;
  if (releaseRunning) {
    reason = `a ${workflowId} run is in progress`;
  } else if (failedRun) {
    reason = `${workflowId} run ${failedRun.id} on ${branch} concluded ${failedRun.conclusion}`;
  } else if (tagged) {
    prepareNext = branch === 'main' && !releaseRun && latest.tag_name === `v${appVersion}`;
    reason = prepareNext
      ? `v${appVersion} is already published; prepare the next version bump pull request`
      : `v${appVersion} is already released; merge the version bump pull request`;
  } else if (!hasChanges) {
    reason = `${branch} has no changes since ${releasedCommit}`;
  } else if (fixes.length > 0) {
    release = true;
    reason = 'security fixes since the latest release';
  } else if (monthElapsed) {
    release = true;
    reason = `a month has passed since the latest release`;
  } else {
    reason = `no security fixes, next monthly release is due around ${anniversary.toISOString().slice(0, 10)}`;
  }
  if (release && releaseRun) {
    const releasedVersion = await appVersionAt({ github, owner, repo, ref: releasedCommit });
    const tag = `v${releasedVersion}`;
    try {
      const { data } = await github.rest.repos.getReleaseByTag({ owner, repo, tag });
      if (data.draft) {
        release = false;
      }
    } catch (error) {
      if (error.status !== 404) {
        throw error;
      }
      // A read-only token may not see a draft release.
      release = false;
    }
    if (!release) {
      reason = `publish the GitHub release for ${tag} before releasing again`;
    }
  }
  if (release || prepareNext) {
    const releases = await github.paginate(github.rest.repos.listReleases, { owner, repo, per_page: 100 },
      (response, done) => {
        const draft = response.data.find(item => item.draft);
        if (draft) {
          done();
        }
        return draft ? [draft] : [];
      });
    if (releases.length > 0) {
      release = false;
      prepareNext = false;
      reason = `publish the existing GitHub release draft for ${releases[0].tag_name} before releasing again`;
    }
  }
  // A release run that started while the alerts were read may already publish these fixes, and one that
  // finished changed the latest release or the pause this decision relied on
  if ((release || prepareNext) && runState(await releaseRuns({ github, owner, repo, workflowId })) !== runState(runs)) {
    release = false;
    prepareNext = false;
    reason = `${workflowId} runs changed while deciding`;
  }
  const decision = `${release ? 'release' : prepareNext ? 'prepare' : 'skip'}: ${reason}`;
  core.info(`Decision: ${decision}`);

  await core.summary
    .addHeading('Auto release', 2)
    .addRaw(`Latest release: ${releaseSource}`, true)
    .addRaw(commitSummary, true)
    .addRaw(`Decision: ${decision}${dryRun ? ' (dry run)' : ''}`, true)
    .addTable([
      ['Source', 'Alert', 'Severity', 'Subject', 'Fixed at'].map(data => ({ data, header: true })),
      ...fixes.map(f => [f.source, f.number ? `#${f.number}` : '', f.severity, f.subject, f.fixedAt]),
    ])
    .write();

  if (failedRun) {
    core.setFailed(`Automatic releases are paused: ${workflowId} run ${failedRun.id} on ${branch} concluded `
      + `${failedRun.conclusion} (${failedRun.html_url}). Depending on where it stopped, a new run fails at the same `
      + 'step or publishes the same commits again under the next version. Re-run its failed jobs, or start '
      + `${workflowId} once the cause is fixed; automatic releases resume after a ${workflowId} run on ${branch} `
      + 'succeeds.');
  }
  if ((release || prepareNext) && !dryRun) {
    const inputs = { 'dry-run': 'false' };
    if (prepareNext) {
      inputs['prepare-next'] = 'true';
    }
    await github.rest.actions.createWorkflowDispatch({
      owner, repo, workflow_id: workflowId, ref: branch, inputs,
    });
    core.info(`Started ${workflowId} on ${branch}`);
  }
  return { release, reason, fixes };
};

const CHART = 'charts/qubership-monitoring-operator/Chart.yaml';

async function isDeferredRun(github, owner, repo, run) {
  const { data: { jobs } } = await github.rest.actions.listJobsForWorkflowRunAttempt({
    owner, repo, run_id: run.id, attempt_number: run.run_attempt, per_page: 100,
  });
  return jobs.some(job => job.name === 'Release deferred' && job.conclusion === 'success');
}

async function resumedReleaseDate({ github, owner, repo, branch, resumeTag, resumedCommit, runs }) {
  const { data: { object } } = await github.rest.git.getRef({ owner, repo, ref: `tags/${resumeTag}` });
  if (object.type === 'tag') {
    const { data: tag } = await github.rest.git.getTag({ owner, repo, tag_sha: object.sha });
    const date = /^Release started at: (\S+)$/m.exec(tag.message)?.[1];
    if (tag.object.sha === resumedCommit.sha && date && Number.isFinite(Date.parse(date))) {
      return date;
    }
  }

  // Legacy tags have no run metadata. A unique attempt can supply the date after excluding deferrals.
  const candidates = [];
  for (const run of runs) {
    if (run.head_branch !== branch || run.head_sha !== resumedCommit.sha || RESUME_TITLE.test(run.display_title)) {
      continue;
    }
    if (run.conclusion !== 'success' || !await isDeferredRun(github, owner, repo, run)) {
      candidates.push(run);
    }
  }
  return candidates.length === 1 ? candidates[0].created_at : resumedCommit.commit.committer.date;
}

async function appVersionAt({ github, owner, repo, ref }) {
  const { data: chart } = await github.rest.repos.getContent({ owner, repo, path: CHART, ref });
  const appVersion = /^appVersion:[ \t]*([0-9]+\.[0-9]+\.[0-9]+)[ \t]*\r?$/m.exec(
    Buffer.from(chart.content, 'base64').toString(),
  )?.[1];
  if (!appVersion) {
    throw new Error(`${CHART} at ${ref} must specify appVersion as MAJOR.MINOR.PATCH`);
  }
  return appVersion;
}

// Every run of the release workflow on every branch except dry runs, newest first. A re-run keeps the creation time of
// its run, so only the whole list shows an old run that runs again.
async function releaseRuns({ github, owner, repo, workflowId }) {
  const runs = await github.paginate(github.rest.actions.listWorkflowRuns,
    { owner, repo, workflow_id: workflowId, per_page: 100 });
  return runs.filter(r => !r.display_title.endsWith(' (dry run)')
    && (r.display_title !== 'Prepare next release' || r.status !== 'completed'));
}

const runState = runs => JSON.stringify(runs.map(r => [r.id, r.run_attempt, r.status, r.conclusion, r.updated_at]));

// The documentation site, repository tooling, and workflows never ship. The go.mod modules build the operator and
// etcd-certs-to-secret images, and test/robot-tests builds the integration tests image the chart installs.
const UNSHIPPED_MANIFEST = /^(site|tools|\.github)\//;

// Only runtime dependencies ship
const ships = a => a.dependency.scope === 'runtime' && !UNSHIPPED_MANIFEST.test(a.dependency.manifest_path);

// A Dependabot alert is fixed once the manifest on the default branch no longer has the vulnerable version.
// Moving a manifest also fixes its alerts and opens the same ones at the new path, so an advisory that is still
// open for the same package in a shipped manifest does not count.
async function dependabotFixes({ github, owner, repo, releasedAt }) {
  const fixed = await github.paginate(github.rest.dependabot.listAlertsForRepo,
    { owner, repo, state: 'fixed', per_page: 100 });
  const open = await github.paginate(github.rest.dependabot.listAlertsForRepo,
    { owner, repo, state: 'open', per_page: 100 });
  const key = a => `${a.security_advisory.ghsa_id} ${a.dependency.package.ecosystem}:${a.dependency.package.name}`;
  const stillOpen = new Set(open.filter(ships).map(key));
  return fixed
    .filter(a => new Date(a.fixed_at) > releasedAt
      && ships(a)
      && !stillOpen.has(key(a)))
    .map(a => ({
      source: 'Dependabot',
      number: a.number,
      severity: a.security_advisory.severity,
      subject: `${a.dependency.package.name} (${a.dependency.manifest_path})`,
      fixedAt: a.fixed_at,
    }));
}

async function codeScanningFixes({ github, owner, repo, branch, releasedAt }) {
  const fixed = await github.paginate(github.rest.codeScanning.listAlertsForRepo,
    { owner, repo, state: 'fixed', ref: `refs/heads/${branch}`, per_page: 100 });
  // Image scans can record a fix after it has already shipped. Count source alerts until scans compare the released
  // image with main directly. Scorecard reports repository settings rather than vulnerabilities.
  return fixed
    .filter(a => new Date(a.fixed_at) > releasedAt
      && a.tool.name !== 'Scorecard'
      && !IMAGE_SCANNERS.has(a.tool.name)
      && a.rule.security_severity_level)
    .map(a => ({
      source: a.tool.name,
      number: a.number,
      severity: a.rule.security_severity_level,
      subject: `${a.rule.id} (${a.most_recent_instance.category})`,
      fixedAt: a.fixed_at,
    }));
}
