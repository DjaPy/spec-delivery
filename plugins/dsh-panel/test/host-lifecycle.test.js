import assert from 'node:assert/strict';
import { PassThrough } from 'node:stream';
import { test } from 'node:test';
import { createPanel } from '../panel.js';

const root = '/project';
const schema = 1;
const methods = ['status', 'feature/status', 'gate/list', 'run/list', 'gate/show', 'run/show', 'gate/accept', 'gate/comment', 'step/run', 'apply'];

function scriptedHandle({ gateList = () => ({ schema, root, gates: [] }), errors = {}, holdInitialize, waitForExit, terminate } = {}) {
  const stdin = new PassThrough(), stdout = new PassThrough(), stderr = new PassThrough();
  const ended = Promise.withResolvers();
  const requests = [];
  const replies = {
    initialize: { protocol: 1, root, methods },
    status: { schema, root, changes: [] },
    'feature/status': { schema, root, features: [] },
    'run/list': { schema, runs: [{ id: 'saved-run' }] },
  };
  stdin.on('data', frame => {
    const { id, method } = JSON.parse(frame.subarray(frame.indexOf('\r\n\r\n') + 4));
    requests.push(method);
    if (method === 'initialize' && holdInitialize) {
      holdInitialize();
      return;
    }
    const result = method === 'gate/list' ? gateList() : (replies[method] ?? { schema, root });
    const payload = errors[method] ? { error: errors[method] } : { result };
    const body = JSON.stringify({ jsonrpc: '2.0', id, ...payload });
    stdout.write(`Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`);
  });
  stdin.on('end', () => {
    stdout.end();
    stderr.end();
    ended.resolve({ exitCode: 0, signal: null });
  });
  return {
    stdin, stdout, stderr, requests, done: ended.promise,
    waitForExit: waitForExit ?? (() => ended.promise.then(() => true)),
    terminate: terminate ?? (() => assert.fail('Процесс должен остановиться по EOF')),
  };
}

function host(t, makeHandle) {
  const session = { id: 'session-1' };
  const processes = [];
  const ctx = {
    on() {},
    agents: new Map([[session.id, { session }]]),
    workingDirectory: { get: () => root },
    sandboxPolicy: { resolve: () => ({ mode: 'workspace-write', workspaceRoot: root }) },
    sandbox: { async confine(argv) { return { argv, enforcement: 'full' }; } },
    subprocess: {
      async resolveExecutable() { return '/bin/sdd'; },
      spawn() {
        const handle = makeHandle(processes.length);
        processes.push(handle);
        return handle;
      },
    },
  };
  const mount = () => {
    const panel = createPanel(ctx, 'sdd');
    t.after(() => panel.dispose());
    return panel;
  };
  return { panel: mount(), mount, session, processes, signal: AbortSignal.timeout(2_000) };
}

test('Host различает таймаут initialize, отмену и ответ с ошибкой', { timeout: 5_000 }, async t => {
  for (const cause of ['timeout', 'canceled', 'rpc-error']) {
    await t.test(cause, async t => {
      const clock = new AbortController();
      const requested = Promise.withResolvers();
      const client = new AbortController();
      const realTimeout = AbortSignal.timeout.bind(AbortSignal);
      t.mock.method(AbortSignal, 'timeout', ms => {
        if (ms === 12_000 && !clock.signal.aborted) return clock.signal;
        return realTimeout(ms);
      });
      const { panel, session, processes } = host(t, index => {
        if (index !== 0) return scriptedHandle();
        if (cause === 'rpc-error') {
          return scriptedHandle({ errors: { initialize: { code: -32602, message: 'неподдерживаемая версия' } } });
        }
        return scriptedHandle({ holdInitialize: requested.resolve });
      });
      const stream = panel.watch(session, client.signal);
      const first = stream.next();
      if (cause === 'rpc-error') {
        await assert.rejects(first, { code: -32602, message: 'неподдерживаемая версия' });
      } else {
        await requested.promise;
        if (cause === 'timeout') {
          clock.abort(new DOMException('истёк срок', 'TimeoutError'));
          await assert.rejects(first, { code: 'initialize-timeout', message: 'sdd не ответил на initialize за 12 с.' });
        } else {
          const closed = new DOMException('вкладка закрыта', 'AbortError');
          client.abort(closed);
          clock.abort(new DOMException('истёк срок', 'TimeoutError'));
          await assert.rejects(first, error => error === closed);
        }
      }
      assert.deepEqual(processes[0].requests, ['initialize']);
      const second = panel.watch(session, realTimeout(2_000));
      t.after(() => second.return());
      assert.equal((await second.next()).value.root, root);
      assert.equal(processes.length, 2);
      await second.return();
    });
  }
});

test('при несовпадении или отсутствии корня gate/list Host не отдаёт гейты и прогоны и не пишет в sdd', async t => {
  const gate = { change: 'demo', step: '1', attempt: 1, post: 'a'.repeat(40), state: 'pending' };
  const gates = [gate];
  const cases = [
    [{ schema, root: '/other-project', gates }, 'scope-mismatch'],
    [{ schema, gates }, 'scope-unverified'],
  ];
  for (const [doc, code] of cases) {
    await t.test(code, async t => {
      const { panel, session, processes, signal } = host(t, () => scriptedHandle({ gateList: () => doc }));
      const stream = panel.watch(session, signal);
      t.after(() => stream.return());
      const { value: snapshot, done } = await stream.next();
      assert.equal(done, false);
      assert.equal(snapshot.root, root);
      assert.equal(snapshot.writable, false);
      assert.equal(snapshot.gates, null);
      assert.equal(snapshot.runs, null);
      assert.deepEqual(snapshot.changes, { schema, root, changes: [] });
      assert.deepEqual(snapshot.features, { schema, root, features: [] });
      assert.deepEqual(snapshot.issues.map(({ part, code }) => [part, code]).sort(), [['gates', code], ['runs', code]]);

      const { generation } = snapshot;
      const { change, step, attempt, post } = gate;
      await assert.rejects(panel.run(session, generation, { change, step, agent: 'pi' }, signal), { code });
      await assert.rejects(panel.decide(session, generation, { action: 'accept', change, step, attempt, post }, signal), { code });
      await assert.rejects(panel.readGate(session, change, step, signal), { code });
      await assert.rejects(panel.readRun(session, 'saved-run', signal), { code });
      assert.deepEqual(await panel.readChange(session, change, signal), { schema, root, changes: [] });
      assert.equal(processes.length, 1);
      assert.deepEqual(new Set(processes[0].requests), new Set(['initialize', 'status', 'feature/status', 'gate/list']));
      await stream.return();
    });
  }
});

test('обзор из своего корня не разрешает запись после смены корня gate/list', async t => {
  let gateRoot = root;
  const { panel, session, processes, signal } = host(t, () => scriptedHandle({
    gateList: () => ({ schema, root: gateRoot, gates: [] }),
  }));
  const stream = panel.watch(session, signal);
  t.after(() => stream.return());
  const { value: before } = await stream.next();
  assert.equal(before.writable, true);
  assert.deepEqual(before.runs, { schema, runs: [{ id: 'saved-run' }] });
  const [{ requests }] = processes;
  assert.ok(requests.indexOf('gate/list') < requests.indexOf('run/list'));

  const offset = requests.length;
  gateRoot = '/other-project';
  // The Host must detect the root change without a notification or a new overview frame.
  await assert.rejects(panel.run(session, before.generation, { change: 'demo', agent: 'pi' }, signal), {
    code: 'scope-mismatch',
  });
  assert.deepEqual(requests.slice(offset), ['gate/list']);
  await stream.return();
});

test('поздний выход управляемого диапазона разблокирует следующую попытку подключения', { timeout: 5_000 }, async t => {
  let rangeExited = false;
  const calls = [];
  const { panel, session, processes, signal } = host(t, index => index === 0 ? scriptedHandle({
    async waitForExit(signal) {
      assert.ok(signal instanceof AbortSignal);
      assert.equal(signal.aborted, false);
      calls.push('wait');
      return rangeExited;
    },
    terminate() { calls.push('terminate'); },
  }) : scriptedHandle());

  const before = await panel.overview(session, signal);
  assert.deepEqual(await processes[0].done, { exitCode: 0, signal: null });
  // The stubbed waits let the first shutdown sequence finish in one turn of the event loop.
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(calls, ['wait', 'terminate', 'wait']);
  await assert.rejects(panel.overview(session, signal), { code: 'shutdown-timeout' });
  assert.equal(processes.length, 1, 'Выход команды не подтверждает завершение всего диапазона');
  assert.deepEqual(calls, ['wait', 'terminate', 'wait', 'wait']);

  rangeExited = true;
  const after = await panel.overview(session, signal);
  assert.deepEqual(calls, ['wait', 'terminate', 'wait', 'wait', 'wait']);
  assert.equal(processes.length, 2);
  assert.equal(after.root, root);
  assert.notEqual(after.generation, before.generation);
});

test('выгрузка не позволяет повторно запустить sdd до выхода прежней группы', { timeout: 5_000 }, async t => {
  let stopped = false;
  const { panel, mount, session, processes, signal } = host(t, index => index === 0 ? scriptedHandle({
    async waitForExit() { return stopped; },
    terminate() {},
  }) : scriptedHandle());
  const stream = panel.watch(session, signal);
  const { value: before } = await stream.next();
  const replacement = mount();
  await assert.rejects(replacement.overview(session, signal), { code: 'busy' });
  await panel.dispose();
  await stream.return();
  await processes[0].done;
  await assert.rejects(replacement.overview(session, signal), { code: 'shutdown-timeout' });
  assert.equal(processes.length, 1);
  stopped = true;
  const after = await replacement.overview(session, signal);
  assert.equal(processes.length, 2);
  assert.notEqual(after.generation, before.generation);
});

test('после отправки решения общая ошибка не обещает отсутствие изменений', async t => {
  for (const [code, reported] of [[-32000, 'outcome-unknown'], [-32603, 'outcome-unknown'], [-32001, -32001]]) {
    await t.test(String(code), async t => {
      const { panel, session, processes, signal } = host(t, () => scriptedHandle({
        errors: { 'gate/comment': { code, message: 'Диагностика теста' } },
      }));
      const stream = panel.watch(session, signal);
      try {
        const { value: before } = await stream.next();
        await assert.rejects(panel.decide(session, before.generation, {
          action: 'comment', change: 'demo', step: '1', attempt: 1, post: 'a'.repeat(40),
          file: 'a.txt', line: 1, text: 'Проверка неопределённого результата',
        }, signal), { code: reported });
        assert.equal(processes[0].requests.filter(method => method === 'gate/comment').length, 1);
      } finally {
        await stream.return();
      }
    });
  }
});

test('успешное прямое чтение после сбоя проверки корня освежает обзор', async t => {
  let readable = false;
  const { panel, session, signal } = host(t, () => scriptedHandle({
    gateList: () => readable ? { schema, root, gates: [] } : { schema, gates: [] },
  }));
  const stream = panel.watch(session, signal);
  try {
    const { value: before } = await stream.next();
    assert.equal(before.writable, false);
    readable = true;
    await panel.readGate(session, 'demo', '1', signal);
    const { value: after } = await stream.next();
    assert.equal(after.generation, before.generation);
    assert.equal(after.writable, true);
    assert.deepEqual(after.gates.gates, []);
  } finally {
    await stream.return();
  }
});
