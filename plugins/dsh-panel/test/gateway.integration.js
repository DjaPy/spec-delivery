import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import { registerHooks } from 'node:module';
import { join } from 'node:path';
import { PassThrough } from 'node:stream';
import { after, test } from 'node:test';
import { liveFixture, waitUntil } from './live-sdd-fixture.js';
import { pathToFileURL } from 'node:url';
import { runInNewContext } from 'node:vm';

const rootOfBundle = new URL('../', import.meta.url).href;
const installedAnchor = pathToFileURL(`${process.env.DSH_INSTALL_DIR}/package.json`).href;
const hook = registerHooks({
  resolve(name, context, next) {
    if (context.parentURL?.startsWith(rootOfBundle) && (name.startsWith('@deepseek-ai/') || name === 'zod')) {
      return next(name, { ...context, parentURL: installedAnchor });
    }
    return next(name, context);
  },
});
after(() => hook.deregister());

const { Context } = await import('@deepseek-ai/cordis');
const { TypertRegistry } = await import('@deepseek-ai/dsh-typert-registry');
const { SessionStore } = await import('@deepseek-ai/dsh-session');
const { validateTypertManifest } = await import('@deepseek-ai/dsh-typert-loader');
const { RemoteAccessService } = await import('@deepseek-ai/dsh-api-remote-access');
const { TypertGatewayService } = await import('@deepseek-ai/dsh-api-gateway');
const clientGateway = await import('@deepseek-ai/dsh-api-gateway/client');
const { Peer } = await import('@deepseek-ai/dsh-client-connection');
const { PanelRemote } = await import('../index.js');
const { TYPERT, serviceKey } = await import('@workflow-sdd/dsh-panel/typert');

function testHandle(protocol = 2, holdInitialize) {
  const stdin = new PassThrough(), stdout = new PassThrough(), stderr = new PassThrough();
  const ended = Promise.withResolvers();
  const root = '/fixture';
  const methods = ['project/context', 'status', 'feature/status', 'gate/list', 'run/list'];
  const scopeId = 'fixture-scope';
  const results = {
    initialize: { protocol, root, methods },
    'project/context': { root, gitRoot: root, projectPath: '.', scopeId },
    status: { schema: 1, root, changes: [] },
    'feature/status': { schema: 1, root, features: [] },
    'gate/list': { schema: 1, root, scopeId, gates: [] },
    'run/list': { schema: 1, scopeId, runs: [] },
  };
  stdin.on('data', frame => {
    const separator = frame.indexOf('\r\n\r\n');
    const request = JSON.parse(frame.subarray(separator + 4));
    if (request.method === 'initialize' && holdInitialize) {
      holdInitialize();
      return;
    }
    const result = results[request.method] ?? { schema: 1, root };
    const payload = Buffer.from(JSON.stringify({ jsonrpc: '2.0', id: request.id, result }));
    stdout.write(Buffer.concat([Buffer.from(`Content-Length: ${payload.length}\r\n\r\n`), payload]));
  });
  stdin.on('end', () => {
    stdout.end();
    stderr.end();
    ended.resolve({ exitCode: 0, signal: null });
  });
  return { stdin, stdout, stderr, done: ended.promise, waitForExit: () => ended.promise.then(() => true) };
}

async function mountGateway(t, { targets, executable, subprocess, confine }) {
  const ctx = new Context();
  const mounted = [];
  const peers = [];
  t.after(async () => {
    for (const peer of peers) await peer.dispose();
    for (const fiber of mounted.reverse()) await fiber.dispose();
  });
  for (const ctor of [TypertRegistry, RemoteAccessService, TypertGatewayService, SessionStore]) {
    const fiber = ctx.plugin(ctor);
    await fiber;
    mounted.push(fiber);
  }
  const agents = new Map(Object.entries(targets).map(([id, { cwd }]) => [
    id, { id, session: ctx.sessions.create(id, { meta: { cwd } }) },
  ]));
  const obsolete = { id: 'obsolete', session: { id: 'obsolete' } };
  ctx.provide('agents', { get: id => agents.get(id) });
  ctx.provide('workingDirectory', { get: session => (
    session.snapshotEvents().findLast(event => event.type === 'working-directory/change')?.data.cwd ?? session.header.cwd
  ) });
  ctx.provide('sandboxPolicy', { resolve: ({ session }) => ({
    mode: targets[session.id].mode, workspaceRoot: targets[session.id].workspaceRoot ?? targets[session.id].cwd,
  }) });
  ctx.provide('sandbox', { confine });
  ctx.provide('subprocess', subprocess);
  ctx.typert.lookups.register('agent', {
    parameter: 'agent', wire: 'agentId', resource: 'session',
    hostTypeSymbol: '@deepseek-ai/dsh-agent#Agent', wireTypeSymbol: '@deepseek-ai/dsh-session/types#SessionId',
    resolve: id => agents.get(id) ?? (id === obsolete.id ? obsolete : undefined),
  });
  ctx.typert.register(validateTypertManifest('@workflow-sdd/dsh-panel', TYPERT));
  const makePeer = (kind, interactions = 'answer') => {
    const peer = new Peer(ctx, { principal: { kind }, interactions });
    peers.push(peer);
    return peer;
  };
  const owner = makePeer('owner');
  ctx.provide('connection', { browserPeer: owner });
  assert.equal(ctx.connection.browserPeer, owner);
  const fiber = ctx.plugin(PanelRemote, { executable });
  await fiber;
  mounted.push(fiber);
  const request = (method, agentId, args, peer, signal) => ({
    namespace: serviceKey, method, args: { agentId, ...args }, peer, signal,
  });
  return {
    ctx, mounted, owner, makePeer,
    invoke(method, agentId, args, peer = owner) {
      return ctx.typertGateway.invoke(request(method, agentId, args, peer, AbortSignal.timeout(8_000)));
    },
    async watch(agentId, peer = owner) {
      const frames = await ctx.typertGateway.stream(request('watch', agentId, {}, peer, AbortSignal.timeout(25_000)));
      return frames[Symbol.asyncIterator]();
    },
  };
}

test('реальный шлюз DSH: владелец получает обзор и поток, чужой Peer и неверная сессия не запускают sdd', async t => {
  const calls = [];
  const { ctx, mounted, owner, makePeer, invoke, watch } = await mountGateway(t, {
    targets: { current: { cwd: '/fixture', mode: 'workspace-write' } }, executable: 'sdd',
    confine: async argv => ({ argv: ['sandbox', ...argv], enforcement: 'full' }),
    subprocess: {
      resolveExecutable: async () => '/fixture/sdd',
      spawn(spec) { calls.push(spec); return testHandle(); },
    },
  });
  const agent = { id: 'current' };
  const obsolete = { id: 'obsolete' };
  const outsider = makePeer('guest');

  const call = (peer, agentId) => invoke('overview', agentId, {}, peer);
  await assert.rejects(call(owner, 1), { code: 'gateway/input-invalid' });
  await assert.rejects(call(outsider, agent.id), { code: 'remote-access/denied' });
  await assert.rejects(call(owner, obsolete.id), { code: 'sdd-panel/session-unavailable' });
  assert.equal(calls.length, 0);
  assert.equal((await call(owner, agent.id)).root, '/fixture');
  const iterator = await watch(agent.id);
  assert.equal((await iterator.next()).value.root, '/fixture');
  await iterator.return();
  assert.deepEqual(calls[0].argv, ['sandbox', '/fixture/sdd', 'serve', '--stdio']);

  const browser = await mountClientRemote({ ctx, mounted, owner });
  assert.equal(browser.registration.kind, 'workflow-sdd');
  assert.equal(browser.body.spec.key, browser.registration.id);
  const overview = await browser.remote.overview(agent.id);
  assert.equal(overview.ok, true);
  assert.equal(overview.value.root, '/fixture');
  const detail = await browser.remote.readChange(agent.id, 'demo');
  assert.equal(detail.ok, true);
  assert.equal(detail.value.schema, 1);
  await browser.widget.dispose();
  assert.equal(browser.registration, undefined);
  assert.equal(browser.remote, undefined);
});

// Use the real Client Remote over an in-process carrier, without touching the working profile.
async function mountClientRemote({ ctx, mounted, owner }) {
  const client = new Context();
  const clientRegistry = client.plugin(TypertRegistry);
  await clientRegistry;
  mounted.push(clientRegistry);
  client.provide('connection', {
    interactions: 'none',
    rpc: {
      async call(path, endpoint, payload, signal) {
        assert.equal(path, '/api');
        const [namespace, method] = endpoint.split('/');
        const value = await ctx.typertGateway.invoke({ namespace, method, args: payload.args, peer: owner, signal });
        return { ok: true, value };
      },
      open() { throw new Error('В этой части проверки используется unary-вызов.'); },
    },
  });
  const clientFiber = client.plugin({ apply: clientGateway.apply, inject: clientGateway.inject });
  await clientFiber;
  mounted.push(clientFiber);
  let registration;
  let body;
  client.provide('locale', { register: () => () => {}, bind: () => key => key });
  client.provide('sidebarRightTabs', { register(value) { registration = value; return () => { registration = undefined; }; } });
  client.provide('slots', {
    inject(name, register) { register(); },
    register(spec, render) { body = { spec, render }; return () => { body = undefined; }; },
  });
  let web;
  const browserEntrypoint = await readFile(new URL('../client.js', import.meta.url), 'utf8');
  runInNewContext(browserEntrypoint, { window: { __ModuleLoader__: { load: ({ factory }) => { web = factory(() => ({})); } } } });
  const widget = client.plugin(web);
  await widget;
  mounted.push(widget);
  return { widget, get registration() { return registration; }, get body() { return body; },
    get remote() { return client.remote[serviceKey]; } };
}

test('шлюз DSH передаёт причину таймаута initialize и позволяет переподключиться', { timeout: 5_000 }, async t => {
  const clock = new AbortController();
  const requested = Promise.withResolvers();
  const realTimeout = AbortSignal.timeout.bind(AbortSignal);
  t.mock.method(AbortSignal, 'timeout', ms => ms === 12_000 && !clock.signal.aborted ? clock.signal : realTimeout(ms));
  let spawned = 0;
  const { watch } = await mountGateway(t, {
    targets: { current: { cwd: '/fixture', mode: 'workspace-write' } }, executable: 'sdd',
    confine: async argv => ({ argv, enforcement: 'full' }),
    subprocess: {
      resolveExecutable: async () => '/fixture/sdd',
      spawn: () => testHandle(2, spawned++ === 0 ? requested.resolve : undefined),
    },
  });
  const stream = await watch('current');
  const read = stream.next();
  await requested.promise;
  clock.abort(new DOMException('истёк срок', 'TimeoutError'));
  await assert.rejects(read, { code: 'sdd-panel/initialize-timeout', message: 'sdd не ответил на initialize за 12 с.' });
  const retry = await watch('current');
  t.after(() => retry.return());
  assert.equal((await retry.next()).value.root, '/fixture');
  assert.equal(spawned, 2);
  await retry.return();
});

test('несовместимый протокол не отдаёт обзор и не допускает запуск', async t => {
  const { invoke } = await mountGateway(t, {
    targets: { current: { cwd: '/fixture', mode: 'workspace-write' } }, executable: 'sdd',
    confine: async argv => ({ argv, enforcement: 'full' }),
    subprocess: { resolveExecutable: async () => '/fixture/sdd', spawn: () => testHandle(1) },
  });
  await assert.rejects(invoke('overview', 'current'), { code: 'sdd-panel/protocol-version' });
  await assert.rejects(invoke('run', 'current', {
    generation: 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', input: { change: 'demo', agent: 'pi' },
  }), { code: 'sdd-panel/stale-generation' });
});

async function liveGateway(t, fixture, targets) {
  return mountGateway(t, {
    targets, executable: fixture.bin, subprocess: fixture.subprocess,
    // The gateway and child sdd are real, but the platform Sandbox may not be available.
    // This fixture verifies that the policy is passed through, not that the OS enforces it.
    confine: async (argv, policy) => {
      assert.equal(policy.additionalWritableRoots, undefined);
      assert.ok(Object.values(targets).some(target => (target.workspaceRoot ?? target.cwd) === policy.workspaceRoot && target.mode === policy.mode));
      return { argv, enforcement: 'full' };
    },
  });
}

async function watchUntil(iterator, check) {
  for (;;) {
    const { value, done } = await iterator.next();
    assert.equal(done, false, 'Поток обзора закончился до появления ожидаемого состояния');
    if (check(value)) return value;
  }
}

function versionOf({ change, step, attempt, post }) {
  return { change, step, attempt, post };
}

function getGate({ gates }) {
  assert.equal(gates.length, 1);
  return gates[0];
}

test('реальный sdd: из реестра к шагу и конфликту post, одна приёмка без смены отметки', { timeout: 30_000 }, async t => {
  const fixture = await liveFixture(t);
  const project = await fixture.project('first');
  const second = await fixture.project('second');
  const targets = {
    first: { cwd: project.root, mode: 'workspace-write' },
    second: { cwd: second.root, mode: 'workspace-write' },
  };
  const { invoke, watch, owner, makePeer } = await liveGateway(t, fixture, targets);
  const independentOwner = makePeer('owner', 'answer');
  assert.notEqual(independentOwner, owner);
  assert.equal(independentOwner.principal.kind, owner.principal.kind);
  assert.equal(independentOwner.interactions, owner.interactions);
  const stream = await watch('first');
  const otherStream = await watch('second');
  const initial = (await stream.next()).value;
  const other = (await otherStream.next()).value;
  assert.notEqual(initial.generation, other.generation);
  assert.equal(initial.root, project.root);
  assert.equal(other.root, second.root);
  assert.deepEqual(initial.issues, []);
  assert.deepEqual(initial.changes, await project.json('status'));
  assert.deepEqual(initial.features, await project.json('feature', 'status'));
  assert.deepEqual(other.features, await second.json('feature', 'status'));
  assert.equal(fixture.processes.length, 2);

  const [feature] = initial.features.features;
  assert.equal(feature.name, project.feature);
  assert.match(feature.context, /Сотрудники ищут письма/);
  assert.deepEqual(feature.rows.map(row => row.change), [project.change, 'later']);
  const [row, planned] = feature.rows;
  assert.equal(row.source, 'active');
  assert.deepEqual(row.dependencies, [planned.change]);
  assert.equal(planned.source, 'planned');
  assert.equal(row.report, null);
  assert.equal(row.done, false);
  const { change } = row;
  const changeDoc = await invoke('readChange', 'first', { change });
  assert.deepEqual(changeDoc, await project.json('status', change));
  const [{ sections }] = changeDoc.changes;
  const step = String(sections.find(section => section.kind === 'impl').number);
  const { generation } = initial;
  const input = { change, step, agent: 'pi', timeout: '15s' };
  const run = (id = 'first', args = input, peer) => invoke('run', id, { generation, input: args }, peer);
  await assert.rejects(run('second'), { code: 'sdd-panel/stale-generation' });
  await assert.rejects(run('first', { ...input, argv: ['/bin/false'] }), { code: 'gateway/input-invalid' });
  await assert.rejects(run('first', { ...input, scopeId: 'foreign' }), { code: 'gateway/input-invalid' });
  await assert.rejects(run('first', input, makePeer('guest')), { code: 'remote-access/denied' });
  await assert.rejects(run('obsolete'), { code: 'sdd-panel/session-unavailable' });
  await assert.rejects(run('first', input, makePeer('owner', 'none')), { code: 'sdd-panel/access-denied' });
  assert.deepEqual(await invoke('overview', 'first', {}, independentOwner), initial);
  await assert.rejects(run('first', input, independentOwner), { code: 'sdd-panel/access-denied' });
  assert.deepEqual(fixture.processes.map(proc => proc.requests('step/run')), [0, 0]);
  assert.equal(await fixture.executions(), 0);

  const running = run();
  running.catch(() => {});
  const active = await watchUntil(stream, frame => frame.runs?.runs.some(run => run.state === 'running' && run.phase === 'agent'));
  const [record] = active.runs.runs;
  const progress = await invoke('readRun', 'first', { id: record.id });
  assert.equal(progress.run.phase, 'agent');
  assert.equal((await invoke('overview', 'first')).generation, generation);
  await assert.rejects(run('first', { change, agent: 'pi' }), { code: 'sdd-panel/busy' });
  await fixture.release();
  const finished = await running;
  assert.equal(finished.sddCode, 16);
  assert.equal(finished.run.run.id, record.id);
  assert.equal(finished.run.run.gatePending, true);
  const shown = await invoke('readGate', 'first', { change, step });
  const old = getGate(shown);
  assert.equal(old.state, 'pending');
  assert.equal(old.post, finished.run.run.post);
  assert.equal(await readFile(join(project.worktree, 'a.txt'), 'utf8'), 'результат исполнителя\n');

  const replacement = 'результат второго терминала\n';
  await writeFile(join(project.worktree, 'a.txt'), replacement);
  await project.cli('step', 'finish', change, step);
  const updated = await watchUntil(stream, frame => frame.gates?.gates.some(gate => gate.post !== old.post));
  const fresh = getGate(await invoke('readGate', 'first', { change, step }));
  assert.equal(fresh.post, getGate(updated.gates).post);
  assert.equal(fresh.attempt, old.attempt);
  assert.notEqual(fresh.post, old.post);
  assert.equal(fresh.state, 'pending');

  const decide = (id, generation, gate, reason, peer) => invoke('decide', id, {
    generation, input: { action: 'accept', ...versionOf(gate), reason },
  }, peer);
  await assert.rejects(decide('first', generation, fresh, 'Чужое решение', independentOwner), {
    code: 'sdd-panel/access-denied',
  });
  assert.deepEqual(fixture.processes.map(proc => proc.requests('gate/accept')), [0, 0]);
  await assert.rejects(decide('first', generation, old, 'Устаревшее решение'), {
    code: 'sdd-panel/gate-conflict', details: { rpcCode: -32001 },
  });
  await assert.rejects(decide('second', generation, fresh, 'Другая сессия'), { code: 'sdd-panel/stale-generation' });
  await assert.rejects(readFile(project.reportPath), { code: 'ENOENT' });
  assert.equal(await readFile(join(project.worktree, 'a.txt'), 'utf8'), replacement);

  targets.first.mode = 'read-only';
  await assert.rejects(decide('first', generation, fresh, 'Старые разрешения'), { code: 'sdd-panel/stale-generation' });
  const restricted = await watch('first');
  const readonly = (await restricted.next()).value;
  assert.equal(readonly.writable, false);
  assert.notEqual(readonly.generation, generation);
  await assert.rejects(decide('first', readonly.generation, fresh, 'Только чтение'), { code: 'sdd-panel/read-only' });
  await assert.rejects(invoke('run', 'first', { generation: readonly.generation, input }), { code: 'sdd-panel/read-only' });
  await restricted.return();
  await stream.return();

  targets.first.mode = 'workspace-write';
  const reconnected = await watch('first');
  const current = (await reconnected.next()).value;
  assert.notEqual(current.generation, generation);
  assert.deepEqual(getGate(current.gates), getGate(await project.json('gate', 'list')));
  assert.deepEqual(versionOf(getGate(current.gates)), versionOf(fresh));
  await assert.rejects(decide('first', generation, fresh, 'Старая форма'), { code: 'sdd-panel/stale-generation' });
  const [firstProcess, otherProcess] = fixture.processes;
  assert.deepEqual(await firstProcess.done, { exitCode: 0, signal: null });
  assert.equal(await otherProcess.waitForExit(AbortSignal.timeout(25)), false);
  const reason = 'Принята актуальная версия';
  const accepted = await decide('first', current.generation, fresh, reason);
  assert.equal(getGate(accepted).state, 'accepted');
  assert.equal(getGate(accepted).post, fresh.post);
  await assert.rejects(decide('first', current.generation, fresh, reason), { code: 'sdd-panel/gate-conflict' });
  assert.deepEqual(accepted, await project.json('gate', 'show', change, step));
  const after = await watchUntil(reconnected, frame => frame.features?.features[0]?.rows[0]?.report?.count === 1);
  assert.deepEqual(after.features, await project.json('feature', 'status'));
  const [acceptedRow] = after.features.features[0].rows;
  assert.equal(acceptedRow.report.last.step, step);
  assert.equal(acceptedRow.report.last.attempt, fresh.attempt);
  assert.equal(acceptedRow.done, row.done);
  assert.equal(await readFile(project.registryPath, 'utf8'), project.registry);
  const report = await readFile(project.reportPath, 'utf8');
  assert.equal(report.split(' — accepted\n').length - 1, 1);
  assert.ok(report.includes(reason));
  assert.equal(await fixture.executions(), 1);
  assert.deepEqual(await invoke('overview', 'second'), other);
  assert.deepEqual(await second.json('gate', 'list'), other.gates);
  assert.deepEqual(await second.json('feature', 'status'), other.features);
  await reconnected.return();
  await otherStream.return();
});

test('реальный sdd: обычный проект сохраняет комментарий, доработку и откат в отдельных попытках', { timeout: 30_000 }, async t => {
  const fixture = await liveFixture(t);
  const project = await fixture.project('root-operations');
  const { root, worktree, change } = project;
  const { invoke, watch } = await liveGateway(t, fixture, { current: { cwd: root, mode: 'workspace-write' } });
  assert.deepEqual(await invoke('readChange', 'current', { change }), await project.json('status', change));
  const stream = await watch('current');
  t.after(() => stream.return());
  const overview = (await stream.next()).value;
  assert.deepEqual([overview.root, overview.gitRoot, overview.writable], [root, root, true]);
  const { generation } = overview;
  const step = '1';
  const start = () => invoke('run', 'current', { generation, input: { change, step, agent: 'pi' } });
  const decide = (gate, fields) => invoke('decide', 'current', { generation, input: { ...versionOf(gate), ...fields } });
  const readGate = async () => getGate(await invoke('readGate', 'current', { change, step }));
  await fixture.release();

  const firstRun = (await start()).run.run;
  const firstGate = await readGate();
  assert.equal(firstRun.checks.fast.state, 'passed');
  assert.deepEqual([firstGate.attempt, firstGate.state, firstGate.post], [1, 'pending', firstRun.post]);
  assert.equal(firstGate.checks.fast, 'passed');
  const comment = { action: 'comment', file: 'a.txt', line: 1, text: '  Уточнить\nрезультат  ' };
  const receipt = getGate(await decide(firstGate, comment));
  const commented = await readGate();
  assert.deepEqual(receipt, commented);
  assert.deepEqual(versionOf(commented), versionOf(firstGate));
  assert.deepEqual(commented.comments.at(-1), { file: comment.file, line: comment.line, text: 'Уточнить результат', from: null });
  const refined = getGate(await decide(commented, { action: 'refine', kind: 'code' }));
  assert.equal(refined.attempt, 1);
  assert.equal(refined.state, 'refined');
  await assert.rejects(readFile(join(worktree, 'a.txt')), { code: 'ENOENT' });

  const secondRun = (await start()).run.run;
  const secondGate = await readGate();
  assert.notEqual(secondRun.id, firstRun.id);
  assert.deepEqual([secondGate.attempt, secondGate.state, secondGate.post], [2, 'pending', secondRun.post]);
  assert.equal(secondGate.checks.fast, 'passed');
  const rolledBack = getGate(await decide(secondGate, { action: 'rollback' }));
  assert.deepEqual([rolledBack.attempt, rolledBack.state], [2, 'rolled-back']);
  await assert.rejects(readFile(join(worktree, 'a.txt')), { code: 'ENOENT' });
  await stream.return();

  const reopened = await watch('current');
  t.after(() => reopened.return());
  const current = (await reopened.next()).value;
  assert.notEqual(current.generation, generation);
  assert.deepEqual(current.runs.runs.map(run => run.id).sort(), [firstRun.id, secondRun.id].sort());
  for (const run of [firstRun, secondRun]) {
    const { run: saved } = await invoke('readRun', 'current', { id: run.id });
    assert.deepEqual([saved.attempt, saved.post, saved.checks.fast.state], [run.attempt, run.post, 'passed']);
  }
  assert.equal((await readGate()).state, 'rolled-back');
  assert.equal(await fixture.executions(), 2);
  await reopened.return();
});

test('реальный apply без открытых шагов подтверждает успешный полный прогон', { timeout: 20_000 }, async t => {
  const fixture = await liveFixture(t);
  const { root, change, json } = await fixture.project('full-checks', { complete: true });
  const { invoke, watch } = await liveGateway(t, fixture, { current: { cwd: root, mode: 'workspace-write' } });
  const stream = await watch('current');
  t.after(() => stream.return());
  const { value: { generation } } = await stream.next();
  const result = await invoke('run', 'current', { generation, input: { change, agent: 'pi' } });
  const { sddCode, run: { run } } = result;
  assert.deepEqual([sddCode, run.state, run.phase, run.step, run.attempt, run.gatePending, run.checks.full.state],
    [0, 'complete', 'done', null, null, false, 'passed']);
  assert.deepEqual(result.run, await json('run', 'show', run.id));
  assert.equal(await fixture.executions(), 0);
  await stream.return();
});

test('реальные Host и Client Remote читают сохранённые цепочки обычного проекта', { timeout: 100_000 }, async t => {
  const fixture = await liveFixture(t);
  const project = await fixture.historyProject('root-chains');
  const { root, history } = project;
  const gateway = await liveGateway(t, fixture, { current: { cwd: root, mode: 'read-only' } });
  const browser = await mountClientRemote(gateway);
  const overview = await browser.remote.overview('current');
  assert.equal(overview.ok, true);
  const { value } = overview;
  assert.deepEqual([value.root, value.gitRoot, value.writable, value.issues], [root, root, false, []]);
  const listed = value.runs.runs.filter(run => run.kind === 'chain');
  assert.deepEqual(listed.map(run => run.id).sort(), history.chains.map(run => run.id).sort());
  for (const { id, address } of history.chains) {
    const result = await browser.remote.readRun('current', id);
    assert.equal(result.ok, true);
    assert.deepEqual(result.value, await project.json('run', 'show', id));
    const [chain] = result.value.chains;
    assert.deepEqual([chain.id, chain.address, chain.state], [id, address, 'pending']);
    const [feature] = address.split('/');
    assert.deepEqual(chain.links.map(link => [link.change, link.decision]), [[`${feature}-first`, null], [`${feature}-second`, null]]);
    assert.ok(chain.links.every(link => link.commit));
  }
  assert.equal(await fixture.executions(), 0);
});

test('реальный sdd: вложенные проекты сохраняют разные гейты, а diff охватывает весь worktree', { timeout: 40_000 }, async t => {
  const fixture = await liveFixture(t);
  const { gitRoot, messages, feed } = await fixture.monorepo();
  const targets = {
    messages: { cwd: messages.root, mode: 'workspace-write', workspaceRoot: gitRoot },
    feed: { cwd: feed.root, mode: 'workspace-write', workspaceRoot: gitRoot },
    restricted: { cwd: messages.root, mode: 'workspace-write' },
  };
  const { invoke, watch } = await liveGateway(t, fixture, targets);
  const streams = await Promise.all(Object.keys(targets).map(id => watch(id)));
  t.after(async () => { await Promise.all(streams.map(stream => stream.return())); });
  const [main, neighbor, restricted] = await Promise.all(streams.map(async stream => (await stream.next()).value));
  assert.deepEqual([main.root, neighbor.root, restricted.root], [messages.root, feed.root, messages.root]);
  assert.deepEqual([main.gitRoot, neighbor.gitRoot, restricted.gitRoot], [gitRoot, gitRoot, gitRoot]);
  assert.deepEqual([main.writable, neighbor.writable, restricted.writable], [true, true, false]);
  const writeIssue = restricted.issues.find(issue => issue.part === 'write');
  assert.equal(writeIssue.code, 'sandbox-write-blocked');
  assert.ok(writeIssue.message.includes(gitRoot));
  assert.ok(writeIssue.message.includes(messages.root));
  assert.equal(restricted.features.features[0].name, messages.feature);
  assert.deepEqual(restricted.gates.gates, []);

  const input = { change: 'search', step: '1', agent: 'pi' };
  const start = (id, { generation }) => invoke('run', id, { generation, input });
  await assert.rejects(start('restricted', restricted), { code: 'sdd-panel/sandbox-write-blocked' });
  assert.ok(fixture.processes.every(proc => !proc.requests('step/run')));
  await fixture.release();
  const pendingFeed = await start('feed', neighbor);
  const pendingMessages = await start('messages', main);
  assert.equal(pendingMessages.sddCode, 16);
  assert.equal(pendingFeed.sddCode, 16);
  assert.equal(Object.hasOwn(pendingMessages, 'scopeId'), false);
  assert.notEqual(pendingMessages.run.run.id, pendingFeed.run.run.id);

  const readGate = async id => getGate(await invoke('readGate', id, { change: input.change, step: input.step }));
  const shown = await readGate('messages');
  const feedGate = await readGate('feed');
  assert.equal(shown.post, pendingMessages.run.run.post);
  assert.deepEqual(shown.files.map(file => file.path).sort(), ['libs/shared.txt', 'projects/feed/identity.txt', 'projects/messages/a.txt']);
  assert.deepEqual(feedGate.files.map(file => file.path), ['projects/feed/a.txt']);
  await assert.rejects(invoke('readRun', 'feed', { id: pendingMessages.run.run.id }), { code: 'sdd-panel/operation-failed' });
  const decision = { input: { action: 'accept', ...versionOf(shown) } };
  await assert.rejects(invoke('decide', 'restricted', { ...decision, generation: restricted.generation }), { code: 'sdd-panel/sandbox-write-blocked' });
  const accepted = getGate(await invoke('decide', 'messages', { ...decision, generation: main.generation }));
  assert.equal(accepted.state, 'accepted');
  assert.deepEqual(accepted.files, shown.files);
  assert.deepEqual(await readGate('feed'), feedGate);
  assert.equal(await readFile(join(feed.worktreeProject, 'identity.txt'), 'utf8'), 'feed\n');
  assert.equal(await readFile(join(feed.root, 'identity.txt'), 'utf8'), 'feed\n');
  assert.match(await readFile(join(messages.worktree, 'projects', 'feed', 'identity.txt'), 'utf8'), /правка соседа/);
  assert.match(await readFile(messages.reportPath, 'utf8'), /accepted/);
  await assert.rejects(readFile(feed.reportPath), { code: 'ENOENT' });
  assert.equal(await fixture.executions(), 2);
  assert.ok(fixture.processes.every(proc => proc.requests('step/run') <= 1 && proc.requests('gate/accept') <= 1));
});

test('реальный sdd: смена каталога той же сессии закрывает старый процесс и меняет корень', { timeout: 30_000 }, async t => {
  const fixture = await liveFixture(t);
  const before = await fixture.project('before-cd');
  const after = await fixture.project('after-cd');
  const { ctx, invoke, watch } = await liveGateway(t, fixture, {
    current: { cwd: before.root, mode: 'workspace-write' },
  });
  const stream = await watch('current');
  const { generation, root } = (await stream.next()).value;
  assert.equal(root, before.root);
  const [oldProcess] = fixture.processes;
  assert.equal(oldProcess.cwd, before.root);

  // WorkingDirectoryService publishes this entry through Session.append;
  // SessionStore dispatches session/event(session, event) after journaling it.
  const session = ctx.sessions.get('current');
  session.append('working-directory/change', { cwd: after.root });
  // Check before the next read or write, which would recheck the target and could hide a missed event.
  assert.ok(await oldProcess.waitForExit(AbortSignal.timeout(8_000)), 'Событие не остановило старый sdd');
  assert.deepEqual(await oldProcess.done, { exitCode: 0, signal: null });
  await assert.rejects(stream.next(), { code: 'sdd-panel/session-changed' });

  const reconnected = await watch('current');
  const state = (await reconnected.next()).value;
  assert.equal(state.root, after.root);
  assert.deepEqual(state.features, await after.json('feature', 'status'));
  assert.notEqual(state.generation, generation);
  assert.deepEqual(fixture.processes.map(proc => proc.cwd), [before.root, after.root]);
  await assert.rejects(invoke('run', 'current', { generation, input: { change: after.change, step: '1', agent: 'pi' } }), {
    code: 'sdd-panel/stale-generation',
  });
  assert.deepEqual(fixture.processes.map(proc => proc.requests('step/run')), [0, 0]);
  await reconnected.return();
});

test('реальный sdd: потерянный ответ запуска шага не повторяется, новая подписка читает запись', { timeout: 30_000 }, async t => {
  const fixture = await liveFixture(t);
  const { root, change, json } = await fixture.project('disconnect-run');
  const { invoke, watch } = await liveGateway(t, fixture, { current: { cwd: root, mode: 'workspace-write' } });
  const stream = await watch('current');
  const { generation } = (await stream.next()).value;
  const [process] = fixture.processes;
  assert.equal(fixture.processes.length, 1);
  const step = '1';
  const request = { generation, input: { change, step, agent: 'pi' } };
  const pending = assert.rejects(invoke('run', 'current', request), { code: 'sdd-panel/outcome-unknown' });
  pending.catch(() => {});
  const active = await watchUntil(stream, frame => frame.runs?.runs.some(run => run.state === 'running' && run.phase === 'agent'));
  assert.equal(active.runs.runs.length, 1);
  const [{ id }] = active.runs.runs;
  // The agent waits for release, giving us time to block the reply after we get the run ID.
  process.holdOutput();
  await fixture.release();
  const persisted = await waitUntil(async () => {
    const doc = await json('run', 'show', id);
    return doc.run.state === 'pending' && doc.run.gatePending && doc;
  }, 'сохранённый запуск с ожидающим гейтом без ответа');
  const gate = getGate(await json('gate', 'show', change, step));
  assert.equal(gate.state, 'pending');
  assert.equal(persisted.run.post, gate.post);
  process.disconnect();
  await pending;
  assert.deepEqual(await process.done, { exitCode: 0, signal: null });
  await stream.return();

  const reconnected = await watch('current');
  const state = (await reconnected.next()).value;
  assert.equal(state.root, root);
  assert.notEqual(state.generation, generation);
  assert.equal(state.runs.runs.length, 1);
  assert.equal(state.runs.runs[0].id, id);
  assert.equal(state.runs.runs[0].state, 'pending');
  assert.deepEqual(await invoke('readRun', 'current', { id }), persisted);
  assert.deepEqual(getGate(state.gates), gate);
  await assert.rejects(invoke('run', 'current', request), { code: 'sdd-panel/stale-generation' });
  assert.deepEqual(fixture.processes.map(proc => proc.requests('step/run')), [1, 0]);
  assert.equal(await fixture.executions(), 1);
  await reconnected.return();
});

test('реальный sdd: потерянный ответ приёмки не повторяется, новая подписка читает запись', { timeout: 30_000 }, async t => {
  const fixture = await liveFixture(t);
  const { root, change, json, reportPath } = await fixture.project('disconnect');
  const second = await fixture.project('disconnect-other');
  assert.equal(second.change, change);
  const { invoke, watch } = await liveGateway(t, fixture, {
    current: { cwd: root, mode: 'workspace-write' },
    second: { cwd: second.root, mode: 'workspace-write' },
  });
  const stream = await watch('current');
  const { generation } = (await stream.next()).value;
  const otherStream = await watch('second');
  const other = (await otherStream.next()).value;
  assert.equal(other.root, second.root);
  assert.notEqual(other.generation, generation);
  await fixture.release();
  const done = await invoke('run', 'current', { generation, input: { change, agent: 'pi' } });
  assert.equal(done.sddCode, 16);
  const step = done.run.run.step;
  const fresh = getGate(await invoke('readGate', 'current', { change, step }));
  const [process, otherProcess] = fixture.processes;
  assert.deepEqual(fixture.processes.map(proc => proc.cwd), [root, second.root]);
  // Let the root check reply through; block stdout only when the decision is sent.
  const holdAcceptanceReply = frame => {
    if (!frame.includes('"method":"gate/accept"')) return;
    process.stdin.off('data', holdAcceptanceReply);
    process.holdOutput();
  };
  process.stdin.prependListener('data', holdAcceptanceReply);
  const reason = 'Приёмка с потерянным ответом';
  const decision = { generation, input: { action: 'accept', ...versionOf(fresh), reason } };
  const pending = assert.rejects(invoke('decide', 'current', decision), { code: 'sdd-panel/outcome-unknown' });
  pending.catch(() => {});
  await waitUntil(async () => getGate(await json('gate', 'show', change, step)).state === 'accepted', 'сохранённая приёмка без ответа');
  process.disconnect();
  await pending;
  assert.deepEqual(await process.done, { exitCode: 0, signal: null });
  await stream.return();

  const reconnected = await watch('current');
  const state = (await reconnected.next()).value;
  assert.notEqual(state.generation, generation);
  assert.equal(state.root, root);
  assert.deepEqual(fixture.processes.map(proc => proc.cwd), [root, second.root, root]);
  assert.equal(getGate(state.gates).state, 'accepted');
  assert.equal(state.features.features[0].rows[0].report.count, 1);
  await assert.rejects(invoke('decide', 'current', decision), { code: 'sdd-panel/stale-generation' });
  assert.deepEqual(state.features, await json('feature', 'status'));
  assert.deepEqual(fixture.processes.map(proc => proc.requests('gate/accept')), [1, 0, 0]);
  const report = await readFile(reportPath, 'utf8');
  assert.equal(report.split(' — accepted\n').length - 1, 1);
  assert.ok(report.includes(reason));
  assert.equal(await fixture.executions(), 1);

  assert.deepEqual(await invoke('overview', 'second'), other);
  assert.deepEqual(await second.json('gate', 'list'), other.gates);
  assert.deepEqual(await second.json('feature', 'status'), other.features);
  await assert.rejects(readFile(second.reportPath), { code: 'ENOENT' });
  const otherReads = otherProcess.requests('status');
  assert.deepEqual(await invoke('readChange', 'second', { change }), await second.json('status', change));
  assert.equal(otherProcess.requests('status'), otherReads + 1); // The same child process still serves the session.
  assert.equal(fixture.processes.length, 3);
  await reconnected.return();
  await otherStream.return();
});

test('реальный sdd: сохраняются код сбоя исполнителя и гейт для оставленных правок', { timeout: 30_000 }, async t => {
  const fixture = await liveFixture(t);
  const { root, change, json } = await fixture.project('failure');
  const { invoke, watch } = await liveGateway(t, fixture, { current: { cwd: root, mode: 'workspace-write' } });
  const stream = await watch('current');
  const { generation } = (await stream.next()).value;
  await fixture.releaseWithFailure();
  const result = await invoke('run', 'current', { generation, input: { change, step: '1', agent: 'pi' } });
  assert.equal(result.sddCode, 18);
  const { id, state, gatePending } = result.run.run;
  assert.equal(state, 'failed');
  assert.equal(gatePending, true);
  assert.deepEqual(await invoke('readRun', 'current', { id }), await json('run', 'show', id));
  const gate = await invoke('readGate', 'current', { change, step: '1' });
  assert.deepEqual(gate, await json('gate', 'show', change, '1'));
  assert.equal(getGate(gate).post, result.run.run.post);
  await stream.return();
});
