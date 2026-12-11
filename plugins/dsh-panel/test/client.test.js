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
    `    capture({ gateVersion, decisionPacket, gateRouteMismatch, writableSnapshot, createRunReader, readRuns, addressFeature, stepId, gateForRun, sectionMarker });\n${checkpoint}`),
    { capture(value) { model = value; }, window: { __ModuleLoader__: { load: ({ factory }) => factory(() => ({})) } } });
  return model;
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
  for (const invalid of [{ agent: 'shell' }, { step: null }, { argv: ['sdd'] }, { change: 'demo\0' }]) {
    assert.equal(runCodec.safeParse({ change: 'demo', agent: 'pi', ...invalid }).success, false);
  }
  for (const form of [{ action: 'accept', reason: 'Reviewed' }, { action: 'refine', kind: 'both' }, { action: 'rollback' },
    { action: 'comment', file: 'tasks.md', line: 1, text: 'Уточнить' }]) {
    assert.equal(decideCodec.safeParse({ ...version, ...form }).success, true);
  }
  for (const invalid of [{ post: 'short' }, { attempt: 0 }, { line: 1 }, { reason: 'Only for accept' }, { generation }]) {
    assert.equal(decideCodec.safeParse({ ...version, action: 'rollback', ...invalid }).success, false);
  }
});

test('overview wire codec requires a generation and admits partial read data', async () => {
  const { descriptors } = await contribution();
  const codec = descriptors.find(item => item.method === 'watch').result.create();
  const snapshot = { root: '/project', writable: true, changes: null, features: { schema: 1, features: [] },
    gates: null, runs: null, issues: [{ part: 'features', code: '1', message: 'partial' }] };
  assert.equal(codec.safeParse(snapshot).success, false);
  assert.equal(codec.safeParse({ ...snapshot, generation }).success, true);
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
