import assert from 'node:assert/strict';
import { mkdir, mkdtemp, realpath, rm, symlink } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { basename, dirname, join } from 'node:path';
import { test } from 'node:test';
import { sessionTarget, spawnSdd, stopSdd, writeRestriction } from '../process.js';

function fixture(mode = 'workspace-write') {
  const calls = [];
  const policy = { mode, workspaceRoot: '/project', additionalWritableRoots: ['/separate-artifacts'] };
  const session = { id: 'session-1' };
  const handle = {};
  const ctx = {
    workingDirectory: { get: actual => actual === session ? '/project' : null },
    sandboxPolicy: { resolve: () => policy },
    sandbox: { async confine(argv, actual, signal) {
      calls.push(['confine', argv, actual, signal]);
      return { argv: ['/sandbox', ...argv], enforcement: 'full' };
    } },
    subprocess: {
      async resolveExecutable(command) { calls.push(['resolve', command]); return '/bin/sdd'; },
      spawn(spec) { calls.push(['spawn', spec]); return handle; },
    },
  };
  return { calls, ctx, handle, policy, session };
}

test('Host запускает только фиксированный argv, после применения политики сессии', async () => {
  for (const mode of ['read-only', 'workspace-write', 'danger-full-access']) {
    const { calls, ctx, policy, session, handle } = fixture(mode);
    const signal = new AbortController().signal;
    const target = sessionTarget(ctx, session);
    assert.deepEqual(target.policy, { mode, workspaceRoot: '/project' });
    assert.equal(await spawnSdd(ctx, 'sdd', target, signal), handle);
    const expected = mode === 'danger-full-access' ? ['/bin/sdd', 'serve', '--stdio'] : ['/sandbox', '/bin/sdd', 'serve', '--stdio'];
    assert.deepEqual(calls.at(0), ['resolve', 'sdd']);
    if (mode === 'danger-full-access') assert.deepEqual(calls.map(([kind]) => kind), ['resolve', 'spawn']);
    else assert.deepEqual(calls.at(1), ['confine', expected.slice(1), { mode, workspaceRoot: '/project' }, signal]);
    assert.deepEqual(policy.additionalWritableRoots, ['/separate-artifacts']);
    policy.additionalWritableRoots = ['/other'];
    assert.equal(sessionTarget(ctx, session).key, target.key);
    assert.deepEqual(calls.at(-1)[1].argv, expected);
    assert.equal(calls.at(-1)[1].cwd, '/project');
    assert.deepEqual(calls.at(-1)[1].stdio, { stdin: 'pipe', stdout: 'pipe', stderr: 'pipe' });
  }
});

test('Host не запустит sdd при отсутствующем бинаре, неполном sandbox или отмене', async () => {
  const options = [
    ['sdd-not-found', ctx => { ctx.subprocess.resolveExecutable = async () => { throw new Error('missing'); }; }],
    ['sandbox-unavailable', ctx => { ctx.sandbox.confine = async argv => ({ argv, enforcement: 'partial' }); }],
    ['ABORT', (_, controller) => { controller.abort(Object.assign(new Error('Отмена'), { code: 'ABORT' })); }],
  ];
  for (const [code, setup] of options) {
    const { calls, ctx, session } = fixture();
    const controller = new AbortController();
    setup(ctx, controller);
    await assert.rejects(spawnSdd(ctx, 'sdd', sessionTarget(ctx, session), controller.signal), { code });
    assert.ok(calls.every(([kind]) => kind !== 'spawn'));
  }
});

test('граница записи сравнивает физические пути без добавления прав', async t => {
  const base = await realpath(tmpdir());
  const dir = await mkdtemp(join(base, 'sdd-panel-policy-'));
  t.after(async () => {
    assert.equal(dirname(dir), base);
    assert.match(basename(dir), /^sdd-panel-policy-[a-zA-Z0-9]+$/);
    assert.equal(await realpath(dir), dir);
    await rm(dir, { recursive: true, force: true });
  });
  const repo = join(dir, 'repo');
  const project = join(repo, 'project');
  const sibling = join(dir, 'repo-neighbor');
  const workspaceAlias = join(dir, 'workspace-link');
  const siblingAlias = join(repo, 'outside');
  await mkdir(project, { recursive: true });
  await mkdir(sibling);
  await symlink(repo, workspaceAlias, 'dir');
  await symlink(sibling, siblingAlias, 'dir');
  const full = { mode: 'workspace-write', workspaceRoot: workspaceAlias };
  const narrow = { ...full, workspaceRoot: project, additionalWritableRoots: [repo] };
  assert.equal(await writeRestriction(full, repo), null);
  assert.equal(await writeRestriction(full, project), null);
  const restricted = await writeRestriction(narrow, repo);
  assert.equal(restricted.code, 'sandbox-write-blocked');
  assert.ok(restricted.message.includes(project));
  assert.ok(restricted.message.includes(repo));
  const alias = await writeRestriction(full, siblingAlias);
  assert.equal(alias.code, 'sandbox-write-blocked');
  assert.ok(alias.message.includes(sibling));
  assert.equal(await writeRestriction({ ...narrow, mode: 'danger-full-access' }, repo), null);
});

test('остановка ждёт EOF и не сигналит завершившемуся процессу', async () => {
  for (const graceful of [true, false]) {
    const calls = [];
    const answers = [graceful, true];
    await stopSdd({
      stdin: { end() { calls.push('EOF'); } },
      async waitForExit(signal) { assert.ok(signal instanceof AbortSignal); calls.push('wait'); return answers.shift(); },
      terminate() { calls.push('terminate'); },
    });
    assert.deepEqual(calls, graceful ? ['EOF', 'wait'] : ['EOF', 'wait', 'terminate', 'wait']);
  }
});
