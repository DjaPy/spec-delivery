import assert from 'node:assert/strict';
import { PassThrough } from 'node:stream';
import { test } from 'node:test';
import { createPanel } from '../panel.js';

const root = '/project';
const schema = 1;
const methods = ['project/context', 'status', 'feature/status', 'gate/list', 'run/list', 'gate/show', 'run/show',
  'gate/accept', 'gate/refine', 'gate/rollback', 'gate/comment', 'step/run', 'apply'];
const scopeId = 'verified-scope';
const context = { root, gitRoot: root, projectPath: '.', scopeId };
const runId = 'a'.repeat(26);
const runHeader = { id: runId, kind: 'step', phase: 'done', state: 'pending' };

function gateView(fields = {}) {
  return { change: 'demo', step: '1', heading: 'Шаг', attempt: 1, pre: 'a'.repeat(40), post: 'b'.repeat(40),
    state: 'pending', refine: null, reason: null, checks: { fast: 'passed', full: 'unchecked' },
    files: [], findings: [], comments: [], ...fields };
}

function runView(fields = {}) {
  return { id: runId, change: 'demo', step: '1', attempt: 1, pre: 'a'.repeat(40), post: 'b'.repeat(40), agent: 'pi', model: null,
    phase: 'done', state: 'pending', started: '2026-01-01T12:00:00Z', finished: '2026-01-01T12:01:00Z',
    gatePending: true, fixes: 0, checks: { fast: null, full: null }, tail: null, reason: null, ...fields };
}

function scriptedHandle({ replies: custom = {}, errors = {}, holdInitialize, waitForExit, terminate } = {}) {
  const stdin = new PassThrough(), stdout = new PassThrough(), stderr = new PassThrough();
  const ended = Promise.withResolvers();
  const requests = [];
  const replies = {
    initialize: { protocol: 2, root, methods },
    'project/context': context,
    status: { schema, root, changes: [] },
    'feature/status': { schema, root, features: [] },
    'gate/list': { schema, root, scopeId, gates: [] },
    'run/list': { schema, scopeId, runs: [runHeader] },
    ...custom,
  };
  const frames = [];
  const send = payload => {
    const body = JSON.stringify({ jsonrpc: '2.0', ...payload });
    stdout.write(`Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`);
  };
  stdin.on('data', frame => {
    const { id, method, params } = JSON.parse(frame.subarray(frame.indexOf('\r\n\r\n') + 4));
    requests.push(method);
    frames.push({ method, params });
    if (method === 'initialize' && holdInitialize) {
      holdInitialize();
      return;
    }
    const reply = replies[method];
    const result = typeof reply === 'function' ? reply(params) : (reply ?? { schema, root, scopeId });
    const error = typeof errors[method] === 'function' ? errors[method](params) : errors[method];
    send(error ? { id, error } : { id, result });
  });
  stdin.on('end', () => {
    stdout.end();
    stderr.end();
    ended.resolve({ exitCode: 0, signal: null });
  });
  return {
    stdin, stdout, stderr, requests, frames, send, done: ended.promise,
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
        await assert.rejects(first, { code: 'protocol-version' });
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

test('неподтверждённая область отключает исполнение, не скрывая артефакты', async t => {
  const unavailable = { code: -32004, data: { kind: 'scope-unavailable' }, message: 'Нет Git-области.' };
  const cases = [
    ['другой корень OpenSpec', { replies: { 'project/context': { ...context, root: '/other-project' } } }, 'scope-unavailable'],
    ['неканонический путь', { replies: { 'project/context': { ...context, projectPath: '../other' } } }, 'scope-unavailable'],
    ['ошибка RPC', { errors: { 'project/context': unavailable } }, -32004],
    ['чужой список гейтов', { replies: { 'gate/list': { schema, root, scopeId: 'foreign', gates: [] } } }, 'scope-conflict'],
    ['список прогонов без токена', { replies: { 'run/list': { schema, runs: [] } } }, 'scope-conflict'],
  ];
  for (const [name, options, code] of cases) {
    await t.test(name, async t => {
      const { panel, session, processes, signal } = host(t, () => scriptedHandle(options));
      const stream = panel.watch(session, signal);
      try {
        const { value: snapshot } = await stream.next();
        assert.equal(snapshot.root, root);
        assert.equal(snapshot.gitRoot, null);
        assert.equal(snapshot.writable, false);
        assert.equal(snapshot.gates, null);
        assert.equal(snapshot.runs, null);
        assert.deepEqual(snapshot.changes, { schema, root, changes: [] });
        assert.deepEqual(snapshot.features, { schema, root, features: [] });
        const issueCode = code === -32004 ? 'scope-unavailable' : code;
        assert.deepEqual(snapshot.issues.map(({ part, code }) => [part, code]).sort(), [['gates', issueCode], ['runs', issueCode]]);

        const { generation } = snapshot;
        const version = { change: 'demo', step: '1', attempt: 1, post: 'a'.repeat(40) };
        await assert.rejects(panel.run(session, generation, { change: version.change, step: version.step, agent: 'pi' }, signal), { code });
        await assert.rejects(panel.decide(session, generation, { action: 'accept', ...version }, signal), { code });
        await assert.rejects(panel.readGate(session, version.change, version.step, signal), { code });
        await assert.rejects(panel.readRun(session, 'saved-run', signal), { code });
        assert.deepEqual(await panel.readChange(session, version.change, signal), { schema, root, changes: [] });
        assert.equal(processes.length, 1);
        assert.deepEqual(new Set(processes[0].requests), new Set(['initialize', 'status', 'feature/status', 'project/context',
          ...(code === 'scope-conflict' ? ['gate/list', 'run/list'] : [])]));
      } finally {
        await stream.return();
      }
    });
  }
});

test('после смены подтверждения Host блокирует старое поколение до переподключения', async t => {
  let token = scopeId;
  const { panel, session, processes, signal } = host(t, index => scriptedHandle(index === 0 ? {
    replies: { 'project/context': () => ({ ...context, scopeId: token }) },
  } : {}));
  const stream = panel.watch(session, signal);
  t.after(() => stream.return());
  const { value: before } = await stream.next();
  assert.equal(before.writable, true);
  assert.deepEqual(before.runs, { schema, runs: [runHeader] });
  const [{ requests }] = processes;
  const offset = requests.length;
  token = 'unexpected';
  const start = { change: 'demo', agent: 'pi' };
  await assert.rejects(panel.run(session, before.generation, start, signal), { code: 'scope-conflict' });
  assert.deepEqual(requests.slice(offset), ['project/context']);
  token = scopeId;
  const { value: disconnectedScope } = await stream.next();
  assert.equal(disconnectedScope.runs, null);
  assert.notEqual(disconnectedScope.changes, null);
  await assert.rejects(panel.run(session, before.generation, start, signal), { code: 'scope-conflict' });
  const freshStream = panel.watch(session, signal);
  t.after(() => freshStream.return());
  const { value: fresh } = await freshStream.next();
  assert.notEqual(fresh.generation, before.generation);
  assert.equal(fresh.writable, true);
  await assert.rejects(panel.run(session, before.generation, start, signal), { code: 'stale-generation' });
  assert.ok(processes.every(proc => !proc.requests.includes('apply')));
  await freshStream.return();
  await stream.return();
});

test('Host принимает корень связанного worktree и подставляет только свой scopeId', async t => {
  const gitRoot = '/original-repository';
  const gate = gateView({ change: 'search', files: [
    { path: 'libs/core.go', status: 'A' }, { path: 'projects/feed/a.txt', status: 'M' },
  ] });
  const doc = { schema, root: gitRoot, gates: [gate] };
  const scoped = { ...doc, scopeId };
  const accepted = { ...doc, gates: [{ ...gate, state: 'accepted' }] };
  const run = { schema, root: gitRoot, run: runView({ change: gate.change }) };
  const { panel, session, processes, signal } = host(t, () => scriptedHandle({ replies: {
    'project/context': { ...context, gitRoot, projectPath: 'projects/messages' },
    'gate/list': scoped, 'gate/show': scoped, 'gate/accept': { ...accepted, scopeId },
    'run/show': { ...run, scopeId }, apply: { run, sddCode: 16, scopeId },
  } }));
  const stream = panel.watch(session, signal);
  try {
    const { value: overview } = await stream.next();
    assert.equal(overview.writable, true);
    assert.equal(overview.root, root);
    assert.equal(overview.gitRoot, gitRoot);
    assert.deepEqual(overview.gates, doc);
    assert.deepEqual(await panel.readGate(session, gate.change, gate.step, signal), doc);
    assert.deepEqual(await panel.readRun(session, runId, signal), run);
    const start = { change: gate.change, agent: 'pi' };
    assert.deepEqual(await panel.run(session, overview.generation, { ...start, scopeId: 'browser-scope' }, signal), { run, sddCode: 16 });
    const decision = { change: gate.change, step: gate.step, attempt: gate.attempt, post: gate.post };
    assert.deepEqual(await panel.decide(session, overview.generation, { ...decision, action: 'accept' }, signal), accepted);
    const { frames } = processes[0];
    assert.deepEqual(frames.filter(({ method }) => ['apply', 'gate/accept'].includes(method)), [
      { method: 'apply', params: { ...start, scopeId } }, { method: 'gate/accept', params: { ...decision, scopeId } },
    ]);
    assert.ok(frames.filter(({ method }) => !['apply', 'gate/accept'].includes(method)).every(({ params }) => !Object.hasOwn(params, 'scopeId')));
  } finally {
    await stream.return();
  }
});

test('Host различает неверный обзор изменений, неверные детали и читаемый статус без sections', async t => {
  const summary = { name: 'demo', ready: null, readyReason: 'tree-unknown' };
  const { panel, session, signal } = host(t, () => scriptedHandle({ replies: {
    status: ({ change }) => ({ schema, root, changes: !change ? [null]
      : change === 'broken' ? [{ name: change, sections: [null] }] : [summary] }),
  } }));
  const overview = await panel.overview(session, signal);
  assert.equal(overview.changes, null);
  assert.deepEqual(overview.issues.map(({ part, code }) => [part, code]), [['changes', 'response-schema']]);
  assert.deepEqual(overview.features, { schema, root, features: [] });
  assert.deepEqual(overview.gates, { schema, root, gates: [] });
  await assert.rejects(panel.readChange(session, 'broken', signal), { code: 'response-schema' });
  assert.deepEqual(await panel.readChange(session, 'demo', signal), { schema, root, changes: [summary] });
});

test('Host не передаёт неверные записи гейтов и прогонов даже с подтверждённой областью', async t => {
  const gate = gateView();
  const run = runView();
  const { panel, session, processes, signal } = host(t, () => scriptedHandle({ replies: {
    'gate/list': { schema, root, scopeId, gates: [{ ...gate, files: [null] }] },
    'run/list': { schema, scopeId, runs: [runHeader, null] },
    'gate/show': { schema, root, scopeId, gates: [gate] },
    'run/show': ({ id }) => ({ schema, root, scopeId, run: id === run.id ? { ...run, checks: null } : run }),
  } }));
  const stream = panel.watch(session, signal);
  try {
    const { value: snapshot } = await stream.next();
    assert.equal(snapshot.writable, false);
    assert.equal(snapshot.gates, null);
    assert.equal(snapshot.runs, null);
    assert.deepEqual(snapshot.issues.map(({ part, code }) => [part, code]).sort(), [['gates', 'response-schema'], ['runs', 'response-schema']]);
    assert.deepEqual(snapshot.changes, { schema, root, changes: [] });
    assert.equal((await panel.readGate(session, 'demo', '1', signal)).gates[0].change, 'demo');
    await assert.rejects(panel.readGate(session, 'other', '2', signal), { code: 'response-schema' });
    for (const id of [run.id, 'b'.repeat(26)]) {
      await assert.rejects(panel.readRun(session, id, signal), { code: 'response-schema' });
    }
    await assert.rejects(panel.run(session, snapshot.generation, { change: gate.change, agent: 'pi' }, signal), { code: 'response-schema' });
    assert.ok(!processes[0].requests.includes('apply'));
  } finally {
    await stream.return();
  }
});

test('неверная квитанция решения означает неизвестный исход; Host только перечитывает', async t => {
  const gate = gateView();
  const { change, step, attempt, post } = gate;
  const accepted = { ...gate, state: 'accepted' };
  const scoped = gates => ({ schema, root, scopeId, gates });
  const cases = [
    [{ action: 'accept' }, [gate]],
    [{ action: 'accept' }, [{ ...accepted, attempt: 2 }]],
    [{ action: 'accept' }, [{ ...accepted, post: 'c'.repeat(40) }]],
    [{ action: 'accept' }, [accepted, accepted]],
    [{ action: 'accept', reason: 'Проверено' }, [accepted]],
    [{ action: 'refine', kind: 'doc' }, [{ ...gate, state: 'refined', refine: 'code' }]],
    [{ action: 'rollback' }, [accepted]],
    [{ action: 'comment', file: 'a.txt', line: 1, text: 'Новый текст' }, [{ ...gate, comments: [
      { file: 'a.txt', line: 1, text: 'Старый текст', from: null },
    ] }]],
  ];
  for (const [i, [fields, gates]] of cases.entries()) {
    await t.test(`${fields.action} ${i + 1}`, async t => {
      const method = `gate/${fields.action}`;
      const { panel, session, processes, signal } = host(t, () => scriptedHandle({ replies: {
        'gate/list': scoped([gate]), [method]: scoped(gates),
      } }));
      const stream = panel.watch(session, signal);
      try {
        const { value: before } = await stream.next();
        await assert.rejects(panel.decide(session, before.generation, { change, step, attempt, post, ...fields }, signal),
          { code: 'outcome-unknown' });
        assert.deepEqual((await stream.next()).value, before);
        assert.equal(processes[0].requests.filter(request => request === method).length, 1);
      } finally {
        await stream.return();
      }
    });
  }
});

test('Host не объявляет успех запуска по чужому или противоречивому результату', async t => {
  const run = runView();
  const cases = [
    ['apply', { change: 'other' }, 16], ['step/run', { step: '2' }, 16], ['apply', { agent: 'codex' }, 16],
    ['apply', { model: 'other' }, 16], ['step/run', { post: null }, 16], ['step/run', { state: 'failed' }, 16],
    ['apply', {}, 0],
  ];
  for (const [method, fields, sddCode] of cases) {
    await t.test(`${method}: ${JSON.stringify(fields)} (${sddCode})`, async t => {
      const { panel, session, processes, signal } = host(t, () => scriptedHandle({ replies: {
        [method]: { scopeId, run: { schema, root, run: { ...run, ...fields } }, sddCode },
      } }));
      const stream = panel.watch(session, signal);
      try {
        const { value: snapshot } = await stream.next();
        const input = { change: 'demo', agent: 'pi', ...(method === 'step/run' ? { step: '1' } : {}) };
        await assert.rejects(panel.run(session, snapshot.generation, input, signal), { code: 'outcome-unknown' });
        await stream.next();
        assert.equal(processes[0].requests.filter(request => request === method).length, 1);
      } finally {
        await stream.return();
      }
    });
  }
});

test('поток перечитывает обзор по своей предметной версии или общему сигналу', async t => {
  const { panel, session, processes, signal } = host(t, () => scriptedHandle());
  const stream = panel.watch(session, signal);
  try {
    await stream.next();
    const [{ requests, send }] = processes;
    const reads = () => requests.filter(method => method === 'status').length;
    const waiting = stream.next();
    send({ method: 'gate/pending', params: { scopeId: 'foreign' } });
    send({ method: 'run/progress', params: {} });
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(reads(), 1);
    send({ method: 'gate/pending', params: { scopeId } });
    assert.equal((await waiting).done, false);
    assert.equal(reads(), 2);
    for (const event of [{ method: 'run/progress', params: { scopeId } }, { method: 'state/changed' }]) {
      const next = stream.next();
      send(event);
      assert.equal((await next).done, false);
    }
    assert.equal(reads(), 4);
  } finally {
    await stream.return();
  }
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

test('ошибка области после отправки решения не допускает повтор, включая неизвестный исход', async t => {
  const cases = [
    ['отказ сервера', { errors: { 'gate/comment': { code: -32005, data: { kind: 'scope-conflict' }, message: 'Область сменилась.' } } }, -32005],
    ['непроверяемый ответ', { replies: { 'gate/comment': { schema, root, gates: [] } } }, 'outcome-unknown'],
  ];
  for (const [name, options, code] of cases) {
    await t.test(name, async t => {
      const { panel, session, processes, signal } = host(t, () => scriptedHandle(options));
      const stream = panel.watch(session, signal);
      try {
        const { value: before } = await stream.next();
        const decision = { action: 'comment', change: 'demo', step: '1', attempt: 1, post: 'a'.repeat(40),
          file: 'a.txt', line: 1, text: 'Проверка области' };
        await assert.rejects(panel.decide(session, before.generation, decision, signal), { code });
        const { value: after } = await stream.next();
        assert.equal(after.writable, false);
        assert.equal(after.gates, null);
        assert.equal(after.runs, null);
        assert.notEqual(after.features, null);
        await assert.rejects(panel.decide(session, before.generation, decision, signal), { code: 'scope-conflict' });
        assert.equal(processes[0].requests.filter(method => method === 'gate/comment').length, 1);
      } finally {
        await stream.return();
      }
    });
  }
});

test('успешное прямое чтение после первоначальной недоступности области освежает обзор', async t => {
  let readable = false;
  const { panel, session, signal } = host(t, () => scriptedHandle({
    replies: { 'gate/show': { schema, root, scopeId, gates: [gateView()] } },
    errors: { 'project/context': () => readable ? null : { code: -32004, message: 'Нет Git-области.' } },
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
