import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

const source = await readFile(new URL('../client.js', import.meta.url), 'utf8');
const generation = '6f1a4dfa-f194-4af7-884b-1c199079802b';
const otherGeneration = '28f7fc46-cdd4-45e2-a719-2a8389f6b349';
const version = { change: 'demo', step: '1', attempt: 2, post: 'a'.repeat(40) };

async function contribution(registration) {
  let web, metadata;
  runInNewContext(source, { window: { __ModuleLoader__: { load({ factory }) { web = factory(() => ({})); } } } });
  await web.apply({
    effect(apply) { if (registration) apply(); },
    locale: { register(_, labels) { registration.labels = labels; } },
    remote: { $mount(value) { metadata = value; } },
    inject(keys, apply) {
      assert.ok(metadata, 'Remote must be mounted before waiting on its namespace');
      assert.ok(keys.includes('remote.workflowSddPanel'), 'Cordis protects dotted service reads');
      return apply({
        effect(effect) { if (registration) effect(); },
        remote: { workflowSddPanel: {} }, locale: { bind: () => key => registration.labels[registration.language][key] },
        sidebarRightTabs: { register(spec) { registration.tab = spec; } },
        slots: { inject() {} },
      });
    },
  });
  return metadata;
}

// Exercise browser-only pure logic in place, without pretending to render React or a DOM.
function clientModel() {
  let model;
  const checkpoint = '    return {\n      inject:';
  assert.equal(source.split(checkpoint).length, 2, 'unique Client module registration');
  runInNewContext(source.replace(checkpoint,
    `    capture({ gateVersion, decisionPacket, confirmedDecision, confirmedRun, gateRouteMismatch, writableSnapshot, createRunReader, readRuns, addressFeature, stepId, gateForRun, sectionMarker, connectionFeedback, startOverviewWatch });\n${checkpoint}`),
    { AbortController, capture(value) { model = value; }, window: { __ModuleLoader__: { load: ({ factory }) => factory(() => ({})) } } });
  return model;
}

test('при таймауте рукопожатия видны причина и возможность переподключения', () => {
  const { connectionFeedback } = clientModel();
  const t = key => ({ stale: 'Данные могли устареть.', reconnect: 'Подключиться заново', loading: 'Подключение…' })[key];
  const error = { code: 'sdd-panel/initialize-timeout', message: 'sdd не ответил на initialize за 12 с.' };
  for (const data of [undefined, { root: '/project' }]) {
    const feedback = connectionFeedback({ data, error }, true, t);
    assert.equal(feedback.message, `${data ? 'Данные могли устареть. ' : ''}${error.message}`);
    assert.equal(feedback.retryLabel, 'Подключиться заново');
  }
  const replacement = connectionFeedback({}, true, t);
  assert.equal(replacement.message, 'Подключение…');
  assert.equal(replacement.retryLabel, null);
});

test('при явном переподключении видны ход подключения и предупреждение об устаревших данных', async () => {
  const { connectionFeedback } = clientModel();
  const registration = {};
  await contribution(registration);
  const data = { root: '/project' };
  for (const [language, progress] of [
    ['ru', 'Восстанавливаем подключение к SDD…'],
    ['en', 'Reconnecting to SDD…'],
  ]) {
    const t = key => registration.labels[language][key];
    assert.equal(connectionFeedback({ data }, true, t).message, t('stale'));
    const pending = connectionFeedback({ data, reconnecting: true }, true, t);
    assert.equal(pending.message, `${t('stale')} ${progress}`);
    assert.equal(pending.retryLabel, null);
    assert.equal(connectionFeedback({ reconnecting: true }, true, t).message, t('loading'));
    assert.equal(connectionFeedback({ data, reconnecting: true }, false, t).message, t('stale'));
  }
});

for (const outcome of ['ошибка', 'данные']) {
  test(`отменённый поток старой сессии не обновляет новую: ${outcome}`, { timeout: 1500 }, async () => {
    const { startOverviewWatch } = clientModel();
    const newData = { root: '/new' };
    const lateError = Object.assign(new Error('Таймаут initialize'), { code: 'sdd-panel/initialize-timeout' });
    const oldRead = Promise.withResolvers();
    const newRead = Promise.withResolvers();
    const newConnected = Promise.withResolvers();
    const disposed = [];
    let oldReading = false;
    const remote = { watch(sessionId, signal) {
      let first = true;
      return {
        [Symbol.asyncIterator]() { return this; },
        next() {
          if (sessionId === 'old') {
            if (oldReading) return Promise.resolve({ done: true });
            oldReading = true;
            return oldRead.promise;
          }
          if (!first) return newRead.promise;
          first = false;
          return Promise.resolve({ value: newData });
        },
        dispose() {
          assert.equal(signal.aborted, true, 'сигнал отменён до закрытия потока');
          disposed.push(sessionId);
        },
      };
    } };
    let view;
    const onData = data => { view = { data, connected: true }; };
    const onError = error => { view = { data: view?.data, error }; };
    const oldWatch = startOverviewWatch(remote, 'old', onData, onError);
    assert.equal(oldReading, true, 'у старого потока есть незавершённое чтение');
    oldWatch.dispose();
    const newWatch = startOverviewWatch(remote, 'new', data => {
      onData(data);
      newConnected.resolve();
    }, onError);
    try {
      await newConnected.promise;
      const connected = view;
      assert.deepEqual(connected, { data: newData, connected: true });
      if (outcome === 'ошибка') oldRead.reject(lateError);
      else oldRead.resolve({ value: { root: '/old' } });
      await oldWatch.done;
      assert.equal(view, connected, 'новый снимок остаётся подключённым без ошибки старого потока');

      const activeError = new Error('Текущий поток разорван');
      newRead.reject(activeError);
      await newWatch.done;
      assert.deepEqual(view, { data: newData, error: activeError });
    } finally {
      newWatch.dispose();
      oldRead.resolve({ done: true });
      newRead.resolve({ done: true });
      await Promise.all([oldWatch.done, newWatch.done]);
    }
    assert.deepEqual(disposed, ['old', 'new']);
  });
}

test('локализованное название совпадает в меню, вкладке и карточке модуля', async () => {
  const registration = { language: 'ru' };
  await contribution(registration);
  const { tab } = registration;
  assert.equal(tab.id, '@workflow-sdd/dsh-panel');
  assert.equal(tab.kind, 'workflow-sdd');
  assert.equal(tab.guide[0].id, tab.kind);
  for (const [language, title, description] of [
    ['ru', 'Разработка по спецификациям', 'Планируйте изменения, запускайте шаги и принимайте результаты.'],
    ['en', 'Spec-driven development', 'Plan changes, run steps, and review their results.'],
  ]) {
    registration.language = language;
    const { meta } = JSON.parse(await readFile(new URL(`../locale/${language}.json`, import.meta.url), 'utf8'));
    assert.equal(tab.title(), title);
    assert.equal(tab.guide[0].title(), title);
    assert.equal(tab.guide[0].description(), description);
    assert.equal(meta.title, title);
  }
});

test('Client write descriptors use exactly the generation and tagged inputs on the wire', async () => {
  const { descriptors } = await contribution();
  const run = descriptors.find(method => method.method === 'run');
  const decide = descriptors.find(method => method.method === 'decide');
  for (const [entry, type] of [[run, 'RunInput'], [decide, 'DecisionInput']]) {
    assert.equal(Array.from(entry.parameters, field => field.wire).join(','), 'agentId,generation,input');
    assert.equal(entry.parameters[0].lookup, 'agent');
    assert.equal(entry.parameters[2].codec.typeSymbol, `@workflow-sdd/dsh-panel#${type}`);
    assert.equal(entry.cancellation.parameter, 'signal');
    const codec = entry.parameters[1].codec.create();
    assert.equal(codec.parse(generation), generation);
    assert.equal(codec.safeParse('old-project').success, false);
  }
  const runCodec = run.parameters[2].codec.create();
  const decideCodec = decide.parameters[2].codec.create();
  assert.equal(runCodec.safeParse({ change: 'demo', agent: 'codex' }).success, true);
  assert.equal(runCodec.safeParse({ change: 'demo', step: 'review', agent: 'omp', model: 'fixture', timeout: '2m' }).success, true);
  for (const invalid of [{ agent: 'shell' }, { step: null }, { argv: ['sdd'] }, { scopeId: 'foreign' }, { change: 'demo\0' }]) {
    assert.equal(runCodec.safeParse({ change: 'demo', agent: 'pi', ...invalid }).success, false);
  }
  for (const form of [{ action: 'accept', reason: 'Reviewed' }, { action: 'refine', kind: 'both' }, { action: 'rollback' },
    { action: 'comment', file: 'tasks.md', line: 1, text: 'Уточнить' }]) {
    assert.equal(decideCodec.safeParse({ ...version, ...form }).success, true);
  }
  for (const invalid of [{ post: 'short' }, { attempt: 0 }, { line: 1 }, { reason: 'Only for accept' }, { generation }, { scopeId: 'foreign' }]) {
    assert.equal(decideCodec.safeParse({ ...version, action: 'rollback', ...invalid }).success, false);
  }
});

test('overview wire codec requires a generation and admits partial read data', async () => {
  const { descriptors } = await contribution();
  const codec = descriptors.find(item => item.method === 'watch').result.create();
  const root = '/project';
  const changes = { schema: 1, root, changes: [{ name: 'demo', ready: null }] };
  const features = { schema: 1, root, features: [{ name: 'mail', rows: [], issues: null, groomed: null }] };
  const snapshot = { root, gitRoot: null, writable: false, changes: null, features,
    gates: null, runs: null, issues: [{ part: 'features', code: '1', message: 'partial' }] };
  assert.equal(codec.safeParse(snapshot).success, false);
  assert.equal(codec.safeParse({ ...snapshot, generation }).success, true);
  assert.equal(codec.safeParse({ ...snapshot, generation, changes }).success, true);
  for (const artifact of [{ changes: { ...changes, changes: [null] } },
    { changes: { ...changes, changes: [{ ...changes.changes[0], sections: [null] }] } },
    { features: { ...features, features: [null] } },
    { features: { ...features, features: [{ ...features.features[0], rows: [null] }] } }]) {
    assert.equal(codec.safeParse({ ...snapshot, generation, ...artifact }).success, false);
  }
});

test('a decision never swaps the displayed post or crosses a snapshot with revoked rights', () => {
  const { gateVersion, decisionPacket, writableSnapshot, stepId } = clientModel();
  const shown = gateVersion(generation, { ...version, state: 'pending' });
  const draft = { action: 'accept', version: shown };
  assert.equal(gateVersion(generation, { ...version, state: 'accepted' }), null);
  assert.equal(decisionPacket(draft, { ...shown }, { reason: ' ' }).post, version.post);
  for (const change of [{ generation: otherGeneration }, { post: 'b'.repeat(40) }, { attempt: 3 }, { change: 'other' }, { step: '2' }]) {
    assert.equal(decisionPacket(draft, { ...shown, ...change }, { reason: '' }), null);
  }
  assert.equal(decisionPacket(draft, null, { reason: '' }), null);
  const packet = decisionPacket({ action: 'comment', version: shown }, shown, { file: 'a.md', line: '4', message: 'hello' });
  assert.equal(packet.line, 4);
  assert.equal(packet.post, shown.post);
  assert.equal(Object.hasOwn(packet, 'generation'), false);
  const fresh = { generation, writable: true };
  assert.equal(writableSnapshot(fresh, fresh), true);
  assert.equal(writableSnapshot(fresh, { ...fresh, writable: false }), false);
  assert.equal(writableSnapshot(fresh, { ...fresh, generation: otherGeneration }), false);
  assert.equal(writableSnapshot(fresh, null), false);
  assert.equal(stepId({ kind: 'review' }), 'review');
  assert.equal(stepId({ kind: 'fixes' }), 'fixes');
  assert.equal(stepId({ kind: 'impl', number: 2 }), '2');
  assert.equal(stepId({ kind: 'manual' }), null);
});

test('Client подтверждает только решение по отправленной попытке, post и действию', () => {
  const { confirmedDecision } = clientModel();
  const note = { file: 'a.txt', line: 1, from: null, text: 'Обновить текст' };
  const cases = [
    [{ action: 'accept' }, { state: 'accepted', reason: null }],
    [{ action: 'accept', reason: 'Проверено' }, { state: 'accepted', reason: 'Проверено' }],
    [{ action: 'refine', kind: 'both' }, { state: 'refined', refine: 'both' }],
    [{ action: 'rollback' }, { state: 'rolled-back', refine: 'doc' }],
    [{ action: 'comment', file: note.file, line: note.line, text: '\u0085Обновить\nтекст\u200b' }, { state: 'pending', comments: [note] }],
  ];
  for (const [fields, returned] of cases) {
    const input = { ...version, ...fields };
    const gate = { ...version, ...returned };
    assert.equal(confirmedDecision({ gates: [gate] }, input), true, fields.action);
    for (const wrong of [{ change: 'other' }, { step: '2' }, { attempt: 1 }, { post: 'b'.repeat(40) }, { state: 'aborted' }]) {
      assert.equal(confirmedDecision({ gates: [{ ...gate, ...wrong }] }, input), false, fields.action);
    }
    for (const gates of [[gate, gate], [null]]) assert.equal(confirmedDecision({ gates }, input), false);
  }
  assert.equal(confirmedDecision({ gates: [{ ...version, state: 'pending' }] }, { ...version, action: 'accept' }), false);
  assert.equal(confirmedDecision({ gates: [{ ...version, state: 'refined', refine: 'code' }] }, { ...version, action: 'refine', kind: 'doc' }), false);
  const comment = { ...version, action: 'comment', file: note.file, line: note.line, text: note.text };
  for (const wrong of [{ from: 1 }, { file: 'b.txt' }, { line: 2 }, { text: 'Другой текст' }]) {
    assert.equal(confirmedDecision({ gates: [{ ...version, state: 'pending', comments: [note, { ...note, ...wrong }] }] }, comment), false);
  }
});

test('Client не считает неподтверждённый результат успешным запуском', () => {
  const { confirmedRun } = clientModel();
  const input = { change: version.change, step: version.step, agent: 'pi' };
  const root = '/repo';
  const run = { ...version, id: 'a'.repeat(26), agent: 'pi', model: null, phase: 'done', state: 'pending', gatePending: true };
  const confirmed = (fields, code, request = input) => confirmedRun({ schema: 1, root, run: { ...run, ...fields } }, code, root, request);
  assert.equal(confirmed({}, 16), true);
  assert.equal(confirmed({ state: 'failed' }, 18), true, 'после сбоя исполнителя гейт может ждать решения');
  assert.equal(confirmed({ state: 'complete', step: null, gatePending: false, checks: { full: { state: 'passed' } } },
    0, { ...input, step: undefined }), true);
  for (const fields of [{ change: 'other' }, { step: '2' }, { agent: 'codex' }, { model: 'other' }, { post: null },
    { attempt: 0 }, { state: 'running' }, { phase: 'agent' }, { gatePending: false }, { id: null }]) assert.equal(confirmed(fields, 16), false);
  assert.equal(confirmed({}, 0), false);
});

test('цвет отметки раздела зависит только от непротиворечивых счётчиков пунктов', () => {
  const { sectionMarker } = clientModel();
  const cases = [
    [{ done: 3, open: 0, total: 3 }, 'done', 'marksDone · 3 marksOf 3'],
    [{ done: 1, open: 2, total: 3 }, 'partial', 'marksPartial · 1 marksOf 3'],
    [{ done: 0, open: 3, total: 3 }, 'open', 'marksOpen · 0 marksOf 3'],
    [{ done: 0, open: 0, total: 0 }, 'none', 'marksNone'],
    [{ done: 3, open: 1, total: 3 }, 'unknown', 'unknown'],
    [{ done: 3, total: 3 }, 'unknown', 'unknown'],
  ];
  for (const [counts, state, label] of cases) {
    const marker = sectionMarker(counts, key => key);
    assert.equal(marker.state, state);
    assert.equal(marker.label, label);
  }
});

test('the saved run shortcut points only to the matching gate attempt', () => {
  const { gateForRun } = clientModel();
  const run = { change: 'demo', step: '1', attempt: 2, post: version.post, gatePending: true };
  const current = { change: run.change, step: run.step, attempt: run.attempt, post: run.post, state: 'pending' };
  const others = [{ ...current, change: 'other' }, { ...current, step: 'review' }, { ...current, attempt: 3 },
    { ...current, post: 'b'.repeat(40) }, { ...current, state: 'accepted' }];
  assert.equal(gateForRun(run, others), undefined);
  assert.equal(gateForRun(run, [...others, current]), current);
  assert.equal(gateForRun({ ...run, gatePending: false }, [current]), undefined);
  assert.equal(gateForRun(undefined, [current]), undefined);
});

test('a run shortcut requires explicitly reopening a replaced gate before deciding', () => {
  const { gateRouteMismatch } = clientModel();
  const shown = { ...version, generation };
  assert.equal(gateRouteMismatch(shown, { ...shown }), false);
  assert.equal(gateRouteMismatch(shown, { ...shown, post: 'b'.repeat(40) }), true);
  assert.equal(gateRouteMismatch(shown, null), true);
  assert.equal(gateRouteMismatch(null, shown), false);
});

test('a chain with the same terminal header is read again for a new snapshot', async () => {
  const { createRunReader, readRuns } = clientModel();
  const header = { id: 'chain-run', kind: 'chain', phase: 'done', state: 'complete' };
  let calls = 0;
  const reader = createRunReader({ async readRun() {
    calls++;
    if (calls === 3) throw new Error('unreadable');
    return { ok: true, value: { schema: 1, root: '/p', chains: [{ ...header, address: 'mail/search', links: [{ commit: String(calls) }] }] } };
  } }, 'session', '/p');
  const signal = new AbortController().signal;
  const first = {};
  assert.equal((await readRuns(reader, [header], first, signal)).items[0].links[0].commit, '1');
  await readRuns(reader, [header], first, signal);
  assert.equal(calls, 1);
  assert.equal((await readRuns(reader, [header], {}, signal)).items[0].links[0].commit, '2');
  const missing = await readRuns(reader, [header], {}, signal);
  assert.equal(missing.items.length, 0);
  assert.equal(missing.incomplete, true);
});

test('chain run reads are bounded, follow exact addresses and preserve a partial list on error', { timeout: 1500 }, async () => {
  const { createRunReader, readRuns, addressFeature } = clientModel();
  const headers = Array.from({ length: 7 }, (_, n) => ({ id: `run-${n}`, kind: 'chain', phase: 'link', state: 'running' }));
  let running = 0, peak = 0, calls = 0;
  const remote = {
    async readRun(sessionId, id) {
      assert.equal(sessionId, 'session');
      calls++;
      peak = Math.max(peak, ++running);
      await new Promise(resolve => setImmediate(resolve));
      running--;
      const n = Number(id.at(-1));
      if (n === 5) return { ok: false, error: new Error('broken saved record') };
      return { ok: true, value: { schema: 1, root: '/p', chains: [{ ...headers[n],
        address: `${n % 2 === 0 ? 'feature' : 'feature-extra'}/same-name`, links: [{ change: 'same-change' }] }] } };
    },
  };
  const reader = createRunReader(remote, 'session', '/p');
  const stamp = {};
  const signal = new AbortController().signal;
  const { items, incomplete } = await readRuns(reader, headers, stamp, signal);
  assert.equal(peak, 3);
  assert.equal(incomplete, true);
  assert.deepEqual(Array.from(items.filter(item => addressFeature(item.address) === 'feature'), item => item.id),
    ['run-0', 'run-2', 'run-4', 'run-6']);
  assert.equal(addressFeature('feature'), null);
  assert.equal(addressFeature('feature/sub/path'), null);
  await readRuns(reader, headers, stamp, signal);
  assert.equal(calls, 8, 'only previously unreadable record is read twice at same stamp');
  await readRuns(reader, headers, {}, signal);
  assert.equal(calls, 15, 'new snapshot refreshes active runs, even if phase did not change');
});
