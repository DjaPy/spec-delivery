import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

const source = await readFile(new URL('../client.js', import.meta.url), 'utf8');

// Test the pure model inside the module factory without mocking React or the DOM.
function clientModel() {
  let model;
  const checkpoint = '    return {\n      inject:';
  assert.equal(source.split(checkpoint).length, 2, 'единственная точка регистрации клиентского модуля');
  runInNewContext(source.replace(checkpoint,
    `    capture({ recentStepRuns, changeCheckState, runPhases, chainLinkState, unreadableFeatureFile, runOutcome });\n${checkpoint}`),
    { capture(value) { model = value; }, window: { __ModuleLoader__: { load: ({ factory }) => factory(() => ({})) } } });
  return model;
}

const { recentStepRuns, changeCheckState, runPhases, chainLinkState, unreadableFeatureFile, runOutcome } = clientModel();

test('история показывает не более двух исходных прогонов шага в порядке убывания времени', () => {
  const oldest = { step: '1', started: '2026-02-01T07:00:00Z' };
  const newer = { step: '2', started: '2026-02-01T09:00:00+01:00' };
  const newest = { step: 'review', started: '2026-02-01T08:30:00Z' };
  const excluded = [{ step: null, started: '2026-02-02T01:00:00Z' }, { step: '2', started: 'не дата' },
    { step: 'fixes' }, { step: 3, started: '2026-02-02T02:00:00Z' }];
  const result = recentStepRuns([oldest, newest, ...excluded, newer]);
  assert.equal(result.length, 2);
  assert.equal(result[0], newest);
  assert.equal(result[1], newer);
  assert.equal(recentStepRuns(excluded).length, 0);
});

test('сортировка учитывает доли миллисекунды и часовой пояс', () => {
  const first = { id: 'a', step: '1', started: '2026-02-01T08:30:00.123000001Z' };
  const middle = { id: 'b', step: '1', started: '2026-02-01T09:30:00.123000002+01:00' };
  const last = { id: 'c', step: '1', started: '2026-02-01T08:30:00.123000003Z' };
  assert.deepEqual(Array.from(recentStepRuns([first, middle, last]), run => run.id), ['c', 'b']);
});

test('недоступность файла feature не выводится из отсутствия строк или ошибки отдельной строки', () => {
  const registry = 'features/mail/tasks.md';
  const context = 'features/mail/context.md';
  const feature = { issues: [{ code: 'unreadable', path: registry, line: 3 }, { code: 'unreadable', path: context }] };
  assert.equal(unreadableFeatureFile(feature, registry), false);
  assert.equal(unreadableFeatureFile(feature, context), true);
  assert.equal(unreadableFeatureFile({ issues: [] }, registry), false);
  feature.issues.push({ code: 'unreadable', path: registry });
  assert.equal(unreadableFeatureFile(feature, registry), true);
});

test('код ответа отличает успешный исход, приёмку и сбой сохранения при прежней фазе', () => {
  for (const [state, code, key, alert] of [
    ['running', 14, 'runError', true], ['pending', 16, 'runPending', false],
    ['pending', 18, 'runError', true], ['running', 19, 'runInterrupted', true],
    ['complete', 0, 'runCompleted', false], ['complete', 99, 'runError', true],
  ]) {
    const outcome = runOutcome(state, code);
    assert.deepEqual([outcome.key, outcome.alert], [key, alert]);
  }
});

test('состояние проверок изменения определяется готовностью и точной причиной', () => {
  const cases = [
    [{ ready: true }, 'passed'],
    [{ ready: false, readyReason: 'checks-failed' }, 'failed'],
    [{ ready: null, readyReason: 'checks-missing' }, 'missing'],
    [{ ready: null, readyReason: 'checks-stale' }, 'stale'],
    [{ ready: null, readyReason: 'checks-invalid' }, 'invalid'],
    [{ ready: false, readyReason: 'tasks-open' }, 'unknown'],
    [{}, 'unknown'],
  ];
  for (const [change, state] of cases) {
    assert.equal(changeCheckState(change), state, JSON.stringify(change));
  }
});

function phases(run) {
  return Array.from(runPhases(run), ({ id, state }) => [id, state]);
}

test('фазы шага показывают границу активной проверки и завершение перед приёмкой', () => {
  assert.deepEqual(phases({ step: '2', state: 'running', phase: 'fast', fixes: 0 }), [
    ['start', 'done'], ['agent', 'done'], ['fast', 'current'], ['finish', 'future'],
  ]);
  assert.deepEqual(phases({ step: '2', state: 'pending', phase: 'done', fixes: 0, checks: { fast: { state: 'passed' } } }), [
    ['start', 'done'], ['agent', 'done'], ['fast', 'done'], ['finish', 'done'],
  ]);
});

test('у прерванного прогона фаза done не указывает место сбоя', () => {
  const result = phases({ step: '2', state: 'interrupted', phase: 'done', fixes: 0 });
  assert.deepEqual(result.map(([id]) => id), ['start', 'agent', 'fast', 'finish']);
  for (const [id, state] of result) {
    assert.ok(state === 'done' || state === 'unknown', `${id}: ${state}`);
  }
});

test('фаза исправления появляется только при наличии факта об исправлении', () => {
  assert.deepEqual(phases({ step: '2', state: 'running', phase: 'fix', fixes: 1 }), [
    ['start', 'done'], ['agent', 'done'], ['fast', 'unknown'], ['fix', 'current'], ['finish', 'future'],
  ]);
  assert.deepEqual(phases({ step: '2', state: 'running', phase: 'fast', fixes: 1 }), [
    ['start', 'done'], ['agent', 'done'], ['fast', 'current'], ['fix', 'done'], ['finish', 'future'],
  ]);
});

test('недействительная проверка не становится зелёной, а сбой исправления не доказывает повторную проверку', () => {
  const checks = state => ({ fast: { state } });
  const base = { step: '2', phase: 'done', post: 'a'.repeat(40) };
  assert.deepEqual(phases({ ...base, state: 'pending', fixes: 0, checks: checks('invalid') }), [
    ['start', 'done'], ['agent', 'done'], ['fast', 'invalid'], ['finish', 'done'],
  ]);
  assert.deepEqual(phases({ ...base, state: 'failed', fixes: 1, checks: checks('failed') }), [
    ['start', 'unknown'], ['agent', 'unknown'], ['fast', 'failed'], ['fix', 'unknown'], ['finish', 'done'],
  ]);
});

test('полный прогон без шага не показывает фазы агента или быстрой проверки', () => {
  assert.deepEqual(phases({ step: null, state: 'complete', phase: 'done', checks: { full: { state: 'passed' } } }), [
    ['start', 'done'], ['full', 'done'],
  ]);
});

test('статус звена не выводит приёмку из коммита или начало из номера попытки', () => {
  const commit = 'a'.repeat(40);
  const links = [
    { change: 'first', attempt: 1 },
    { change: 'current', attempt: 1 },
    { change: 'next', attempt: 1 },
    { change: 'saved', attempt: 1, commit },
    { change: 'accepted', attempt: 1, decision: 'accepted' },
    { change: 'accepted-with-commit', attempt: 1, commit, decision: 'accepted' },
  ];
  const run = { current: 'current', links };
  assert.equal(chainLinkState({ ...run, state: 'running' }, links[0], 0), 'unknown');
  assert.equal(chainLinkState({ ...run, current: null, state: 'running' }, links[2], 2), 'unknown');
  for (const state of ['blocked', 'interrupted']) {
    const stopped = { ...run, state };
    assert.equal(chainLinkState(stopped, links[1], 1), 'stopped');
    assert.equal(chainLinkState(stopped, links[2], 2), 'future');
    assert.equal(chainLinkState(stopped, links[3], 3), 'saved');
    assert.equal(chainLinkState(stopped, links[4], 4), 'accepted');
    assert.equal(chainLinkState(stopped, links[5], 5), 'accepted');
  }
});
