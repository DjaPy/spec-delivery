import assert from 'node:assert/strict';
import { Buffer } from 'node:buffer';
import { once } from 'node:events';
import { PassThrough, Writable } from 'node:stream';
import { test } from 'node:test';
import { createPanel } from '../panel.js';

async function scriptedOverview(root, reads) {
  const methods = ['project/context', ...Object.keys(reads)];
  const replies = new Map(Object.entries({ initialize: { result: { protocol: 2, root, methods } },
    'project/context': { result: { root, gitRoot: root, projectPath: '.', scopeId: 'test-scope' } }, ...reads }));
  const requests = [];
  const stdout = new PassThrough();
  const stderr = new PassThrough();
  const stdin = new Writable({
    write(chunk, _encoding, callback) {
      const separator = '\r\n\r\n';
      const end = chunk.indexOf(separator);
      const { id, method, params } = JSON.parse(chunk.toString('utf8', end + separator.length));
      requests.push([method, params]);
      const reply = replies.get(method) ?? { error: { code: -32601, message: `Лишний запрос: ${method}` } };
      replies.delete(method);
      const body = JSON.stringify({ jsonrpc: '2.0', id, ...reply });
      stdout.write(`Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`);
      callback();
    },
  });
  const done = once(stdin, 'finish').then(() => {
    stdout.end();
    stderr.end();
    return { exitCode: 0, signal: null };
  });
  const handle = {
    stdin, stdout, stderr, done,
    async waitForExit(signal) {
      if (!stdin.writableFinished) await once(stdin, 'finish', { signal });
      return true;
    },
    terminate() { assert.fail('Сценарий должен завершиться по EOF'); },
  };
  const session = { id: 'session-1' };
  const ctx = {
    on() {},
    agents: new Map([[session.id, { session }]]),
    workingDirectory: { get: () => root },
    sandboxPolicy: { resolve: () => ({ mode: 'workspace-write', workspaceRoot: root }) },
    sandbox: { async confine(argv) { return { argv, enforcement: 'full' }; } },
    subprocess: {
      async resolveExecutable() { return '/bin/sdd'; },
      spawn() { return handle; },
    },
  };
  const panel = createPanel(ctx, 'sdd');
  try {
    const snapshot = await panel.overview(session, AbortSignal.timeout(1_000));
    assert.deepEqual(requests.shift(), ['initialize', { protocol: 2 }]);
    assert.deepEqual(requests.map(([method]) => method).sort(), methods.slice().sort());
    for (const [, params] of requests) assert.deepEqual(params, {});
    return snapshot;
  } finally {
    await panel.dispose();
    stdin.destroy();
    stdout.destroy();
    stderr.destroy();
  }
}

test('Host различает частичный, чужой, недоступный и пустой обзор feature', { timeout: 5_000 }, async t => {
  const root = '/project';
  const schema = 1;
  const registryPath = 'features/mail/tasks.md';
  const unknown = 'документы изменения не читаются';
  const message = 'не удалось прочитать проект: не удалось прочитать документы изменения "search"';
  const partial = { schema, root, features: [{
    name: 'mail', context: 'Пользователь ищет письмо.', contextPath: 'features/mail/context.md', registryPath,
    groomed: null, groomedReason: `проработанность "search" неизвестна: ${unknown}`,
    rows: [
      { change: 'search', intent: 'Найти письмо', line: 1, done: true, dependencies: [], source: 'active',
        sourcePath: 'openspec/changes/search', groomed: null, groomedReason: unknown, report: null },
      { change: 'filters', intent: 'Уточнить поиск', line: 2, done: false, dependencies: ['search'], source: 'planned',
        groomed: false, groomedReason: 'документы изменения ещё не созданы', report: null },
    ],
    issues: [{ path: registryPath, line: 1, code: 'unreadable', message: unknown }],
  }] };
  const foreign = { ...partial, root: '/other-project' };
  const empty = { schema, root, features: [] };
  const readError = { code: -32000, message, data: { sddCode: 13 } };
  const issue = { part: 'features', code: '13', message };
  const withPartial = doc => ({ error: { ...readError, data: { ...readError.data, partial: doc } } });
  const cases = [
    ['свой partial сохраняет строки, неизвестное состояние и предупреждение', withPartial(partial), partial, [issue]],
    ['partial из чужого корня отбрасывается', withPartial(foreign), null, [issue]],
    ['partial с пустым объектом вместо feature отбрасывается', withPartial({ ...partial, features: [{}] }), null, [issue]],
    ['partial с null вместо строки реестра отбрасывается', withPartial({ ...partial,
      features: [{ ...partial.features[0], rows: [null] }] }), null, [issue]],
    ['вариант без находок и отчёта доступен', { result: { ...partial, features: [{ ...partial.features[0], issues: null }] } },
      { ...partial, features: [{ ...partial.features[0], issues: null }] }, []],
    ['ответ из чужого корня отбрасывается даже без ошибки sdd', { result: foreign }, null, [{
      part: 'features', code: 'response-schema', message: 'Некорректная схема или корень в ответе sdd.',
    }]],
    ['ошибка без partial оставляет список недоступным', { error: readError }, null, [issue]],
    ['пустой список доступен без предупреждения', { result: empty }, empty, []],
    ['null вместо feature в успешном ответе не считается пустым списком', { result: { ...empty, features: [null] } }, null, [{
      part: 'features', code: 'response-schema', message: 'Некорректные данные изменений или продуктовых задач в ответе sdd.',
    }]],
  ];
  const changes = { schema, root, changes: [] };
  const gates = { schema, root, gates: [] };
  const runs = { schema, runs: [] };
  const scoped = result => ({ result: { ...result, scopeId: 'test-scope' } });
  for (const [name, reply, features, issues] of cases) {
    await t.test(name, async () => {
      const snapshot = await scriptedOverview(root, {
        status: { result: changes }, 'feature/status': reply, 'gate/list': scoped(gates), 'run/list': scoped(runs),
      });
      assert.equal(snapshot.root, root);
      assert.deepEqual(snapshot.features, features);
      assert.deepEqual(snapshot.issues, issues);
      assert.deepEqual({ changes: snapshot.changes, gates: snapshot.gates, runs: snapshot.runs }, { changes, gates, runs });
    });
  }
});
