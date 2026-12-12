import assert from 'node:assert/strict';
import { execFile, spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp, readFile, realpath, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { basename, dirname, join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { SddConnection } from '../transport.js';

const run = promisify(execFile);
const script = fileURLToPath(new URL('./browser-fixture.mjs', import.meta.url));
const sdd = fileURLToPath(new URL('../../../bin/sdd', import.meta.url));

async function ownFixture(t) {
  const base = await realpath(tmpdir());
  const root = await mkdtemp(join(base, 'sdd-browser-fixture-'));
  t.after(async () => {
    assert.equal(dirname(root), base);
    assert.match(basename(root), /^sdd-browser-fixture-[a-zA-Z0-9]+$/);
    assert.equal(await realpath(root), root);
    await rm(root, { recursive: true, force: true });
  });
  const invoke = (action, ...args) => run(process.execPath, [script, action, root, ...args], {
    timeout: args.includes('--history') ? 80_000 : 12_000,
  });
  const json = async (...args) => JSON.parse((await invoke(...args)).stdout);
  return { root, invoke, json };
}

test('браузерная фикстура сохраняет новый post, не принимая гейт и не переписывая прогон', { timeout: 40_000 }, async t => {
  const { root, invoke, json } = await ownFixture(t);
  await assert.rejects(invoke('refresh'), error => error.code === 1 && /marker/.test(error.stderr));
  const prepared = await json('prepare');
  assert.deepEqual([prepared.root, prepared.feature, prepared.change, prepared.step, prepared.state, prepared.fast],
    [root, 'mail-search', 'demo', '1', 'pending', 'passed']);
  assert.equal(prepared.post, prepared.runPost);
  const { stdout } = await run(sdd, ['feature', 'status', prepared.feature, '--json'], { cwd: root, timeout: 6000 });
  const [feature] = JSON.parse(stdout).features;
  assert.deepEqual(feature.rows.map(row => [row.change, row.source, row.done]), [
    ['demo', 'active', false], ['search-ui', 'planned', false], ['search-index', 'archived', true],
  ]);
  assert.deepEqual(feature.rows[1].dependencies, ['demo']);
  const registry = join(root, 'features', prepared.feature, 'tasks.md');
  const before = await readFile(registry, 'utf8');
  await assert.rejects(invoke('prepare'), error => error.code === 1 && /empty/.test(error.stderr));
  const updated = await json('refresh');
  assert.equal(updated.previousPost, prepared.post);
  assert.notEqual(updated.post, prepared.post);
  assert.deepEqual([updated.attempt, updated.state, updated.fast, updated.runId, updated.runPost, updated.runFast],
    [prepared.attempt, 'pending', 'unchecked', prepared.runId, prepared.post, 'passed']);
  const saved = await json('status');
  assert.deepEqual([saved.attempt, saved.post, saved.state, saved.fast], [updated.attempt, updated.post, 'pending', 'unchecked']);
  assert.equal(await readFile(registry, 'utf8'), before);
});

test('расширенная фикстура даёт три прогона шагов и две одноимённые цепочки, не меняя исходный гейт', { timeout: 100_000 }, async t => {
  const { root, invoke, json } = await ownFixture(t);
  const prepared = await json('prepare', '--history');
  const { stepRuns, chains } = prepared.history;
  assert.deepEqual(stepRuns.map(run => run.change), ['demo', 'history-step-a', 'history-step-b']);
  assert.deepEqual(chains.map(chain => chain.address), ['history-a/search', 'history-b/search']);
  assert.equal(stepRuns[0].id, prepared.runId);
  const ids = [...stepRuns, ...chains].map(record => record.id);
  assert.equal(new Set(ids).size, ids.length);

  const child = spawn(sdd, ['serve', '--stdio'], { cwd: root, stdio: ['pipe', 'pipe', 'pipe'] });
  const done = once(child, 'close').then(([exitCode, signal]) => ({ exitCode, signal }));
  const rpc = new SddConnection({ stdin: child.stdin, stdout: child.stdout, stderr: child.stderr, done });
  const read = (method, params) => rpc.request(method, params, { signal: AbortSignal.timeout(4_000) });
  try {
    assert.equal((await read('initialize', { protocol: 2 })).root, root);
    const { scopeId, ...context } = await read('project/context', {});
    assert.ok(scopeId);
    assert.deepEqual(context, { root, gitRoot: root, projectPath: '.' });
    const { runs, scopeId: listScope } = await read('run/list', {});
    assert.equal(listScope, scopeId);
    assert.deepEqual(runs.filter(run => run.kind === 'step').map(run => run.id).sort(), stepRuns.map(run => run.id).sort());
    assert.deepEqual(runs.filter(run => run.kind === 'chain').map(run => run.id).sort(), chains.map(chain => chain.id).sort());
    let started = 0;
    for (const { change, id } of stepRuns) {
      const { run, scopeId: runScope } = await read('run/show', { id });
      assert.equal(runScope, scopeId);
      assert.deepEqual([run.id, run.change, run.state], [id, change, 'pending']);
      const time = Date.parse(run.started);
      assert.ok(time > started, 'each seeded step run starts later than the preceding one');
      started = time;
    }
    for (const { address, id } of chains) {
      const [name] = address.split('/');
      const { chains: [shown], scopeId: chainScope } = await read('run/show', { id });
      assert.equal(chainScope, scopeId);
      assert.deepEqual([shown.address, shown.id, shown.state], [address, id, 'pending']);
      assert.deepEqual(shown.links.map(link => [link.change, link.decision]), [[`${name}-first`, null], [`${name}-second`, null]]);
      assert.ok(shown.links.every(link => link.commit));
    }
  } finally {
    rpc.close();
    const timer = setTimeout(() => child.kill(), 4_000);
    try { assert.deepEqual(await done, { exitCode: 0, signal: null }); } finally { clearTimeout(timer); }
  }

  // Seeding an existing fixture is refused before mutation, including after a successful seed.
  await assert.rejects(invoke('prepare', '--history'), error => error.code === 1 && /empty/.test(error.stderr));
  const saved = await json('status');
  assert.deepEqual([saved.attempt, saved.state, saved.post, saved.fast, saved.runId, saved.runPost],
    [1, 'pending', prepared.post, 'passed', prepared.runId, prepared.post]);
});
