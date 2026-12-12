import { execFile } from 'node:child_process';
import { createHash } from 'node:crypto';
import { constants } from 'node:fs';
import { access, lstat, mkdir, open, readdir, realpath, rmdir, writeFile } from 'node:fs/promises';
import { delimiter, dirname, isAbsolute, join, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

const exec = promisify(execFile);
const checkout = fileURLToPath(new URL('../../..', import.meta.url));
const sdd = join(checkout, 'bin', 'sdd');
const usage = 'Usage: node plugins/dsh-panel/test/browser-fixture.mjs <prepare|refresh|status> /absolute/canonical-directory [--history (prepare only)]';
const marker = '.browser-fixture/identity.json';
const piBin = '.browser-fixture/bin';
const lock = '.browser-fixture/refresh.lock';
const feature = 'mail-search';
const change = 'demo';
const step = '1';
const worktrees = `.sdd/projects-v2/${createHash('sha256').update('.').digest('hex')}/wt`;
const worktree = `${worktrees}/${change}`;
const artifact = 'search-result.txt';
const output = `${worktree}/${artifact}`;
const initialResult = 'результат исполнителя\n';
const refreshLine = 'browser-fixture: refresh\n';
const hash = /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/;
const runId = /^[a-z2-7]{26}$/;
const gatePendingExit = 16;

const seedFiles = {
  '.gitignore': '/.browser-fixture/\n/.sdd/\n',
  'openspec/config.yaml': 'schema: spec-driven\n',
  'sdd.yaml': `checks:\n  fast:\n    - { name: search-smoke, run: 'test -s ${artifact}' }\n  full:\n    - { name: search-smoke, run: 'test -s ${artifact}' }\n`,
  [`features/${feature}/context.md`]: '# Поиск писем\n\nСотрудники ищут письма по теме. Сначала нужен рабочий поиск, затем интерфейс фильтров.\n',
  [`features/${feature}/tasks.md`]: '# Изменения\n\n- [ ] demo - Сделать поиск писем по теме deps: none\n- [ ] search-ui - Добавить интерфейс поиска deps: demo\n- [x] search-index - Подготовить тестовый индекс deps: none\n',
  [`openspec/changes/${change}/proposal.md`]: '## Mode\n\ninteractive\n\n## Why\n\nСотрудники должны находить письма по теме.\n',
  [`openspec/changes/${change}/tasks.md`]: '## 1. Поиск\n\n- [ ] Добавить поиск по теме\n\n## 2. Пустой результат\n\n- [ ] Показать подсказку, когда письма не найдены\n\n## Review\n\n- [ ] Проверить поиск\n',
  'openspec/changes/cli-diagnostics/proposal.md': '## Mode\n\ninteractive\n\n## Why\n\nУпростить диагностику команд.\n',
  'openspec/changes/cli-diagnostics/tasks.md': '## 1. Диагностика\n\n- [ ] Добавить понятное сообщение об ошибке\n',
  'openspec/changes/archive/2026-01-01-search-index/proposal.md': '## Mode\n\ninteractive\n',
  'openspec/changes/archive/2026-01-01-search-index/tasks.md': '## 1. Индекс\n\n- [x] Подготовить тестовый индекс\n',
};

const historySteps = ['history-step-a', 'history-step-b'];
const historyFeatures = ['history-a', 'history-b'];
const chainLinks = name => [`${name}-first`, `${name}-second`];
const chainPlan = ([first, second]) => `# Проверочная цепочка\n\nBase: main\nClaim: free\nBlock: none\n\n## Links\n\n- ${first} - Подготовить результат.\n- ${second} - Передать результат.\n\n## Log\n`;
const historyFiles = {};
for (const name of historySteps) {
  historyFiles[`openspec/changes/${name}/proposal.md`] = seedFiles[`openspec/changes/${change}/proposal.md`];
  historyFiles[`openspec/changes/${name}/tasks.md`] = '## 1. Проверка истории\n\n- [ ] Сохранить проверочный результат\n\n## Review\n\n- [ ] Проверить результат\n';
}
for (const name of historyFeatures) {
  const [first, second] = chainLinks(name);
  historyFiles[`features/${name}/context.md`] = 'Продуктовая задача для проверки принадлежности цепочки.\n';
  historyFiles[`features/${name}/tasks.md`] = `- [ ] ${first} - Подготовить результат deps: none\n- [ ] ${second} - Передать результат deps: ${first}\n`;
  historyFiles[`features/${name}/chains/search.md`] = chainPlan([first, second]);
  for (const link of [first, second]) {
    historyFiles[`openspec/changes/${link}/proposal.md`] = '## Mode\n\nautonomous\n';
    historyFiles[`openspec/changes/${link}/tasks.md`] = '## 1. Реализация\n\n- [ ] 1.1 Сделать результат.\n\n## Review\n\n- [ ] R1 Проверить.\n';
  }
}
historyFiles['features/history-a/chains/not-run.md'] = chainPlan(chainLinks('history-a'));

// Same local Pi protocol/version as live-sdd-fixture.js and internal/cli/chains_test.go.
// No real runner, credentials or network. Every writable cwd is below the freshly owned root.
const pi = `#!/bin/sh
set -euC
if [ "\${1:-}" = "--version" ]; then printf '0.84.2\\n'; exit; fi
root=\${SDD_BROWSER_ROOT:?}
case "$(pwd -P)" in
  ${[change, ...historySteps].map(name => `"$root/${worktrees}/${name}"`).join('|')})
    printf '%s\\n' 'результат исполнителя' > ${artifact} ;;
  "$root/.browser-fixture/"sdd-review-*)
    test -f inputs/change.diff
    cat >/dev/null
    printf '%s\\n' '{"status":"complete","summary":"Проверено","covered":[7],"findings":[]}' > result.json ;;
  "$root/${worktrees}/".chain-*)
    prompt=$(cat)
    name=$(printf '%s\\n' "$prompt" | sed -n '1s/^Изменение "\\([^"]*\\)".*/\\1/p')
    case "$name" in ${historyFeatures.flatMap(chainLinks).join('|')}) ;; *) exit 14 ;; esac
    tasks="openspec/changes/$name/tasks.md"
    sed 's/\\[ \\] 1\\.1/[x] 1.1/' "$tasks" > "$tasks.next"
    mv "$tasks.next" "$tasks"
    printf '%s\\n' "$name" > "$name.txt"
    if [ ! -f ${artifact} ]; then printf '%s\\n' "$name" > ${artifact}; fi ;;
  *) exit 14 ;;
esac
printf '%s\\n' 'browser-fixture: local Pi completed'
`;

function requireFixture(condition, message) {
  if (!condition) throw new Error(message);
}

async function canonicalRoot(input) {
  requireFixture(isAbsolute(input) && input === resolve(input) && !input.includes(delimiter) && !/[\r\n]/.test(input), usage);
  const root = await realpath(input).catch(() => null);
  requireFixture(root === input && (await lstat(root)).isDirectory(), 'Expected an existing canonical directory (use pwd -P).');
  const source = await realpath(checkout);
  requireFixture(root !== resolve(sep) && root !== source && !root.startsWith(source + sep),
    'Use a disposable directory outside the source checkout.');
  return root;
}

async function checkedPath(root, name, type) {
  const path = join(root, name);
  const info = await lstat(path);
  requireFixture(await realpath(path) === path && (type === 'directory' ? info.isDirectory() : info.isFile() && info.nlink === 1),
    `Expected an unlinked fixture ${type}: ${name}`);
  return path;
}

async function createFile(root, name, data, mode = 0o644) {
  let parent = '.';
  for (const part of dirname(name).split('/').filter(part => part !== '.')) {
    parent = join(parent, part);
    await mkdir(join(root, parent), { mode: 0o700 }).catch(error => {
      if (error.code !== 'EEXIST') throw error;
    });
    await checkedPath(root, parent, 'directory');
  }
  await checkedPath(root, parent, 'directory');
  await writeFile(join(root, name), data, { flag: 'wx', mode });
}

async function openFixtureFile(root, name, flags) {
  const path = await checkedPath(root, name, 'file');
  const file = await open(path, flags | constants.O_NOFOLLOW);
  const info = await file.stat();
  if (info.isFile() && info.nlink === 1) return file;
  await file.close();
  throw new Error(`Expected an unlinked fixture file: ${name}`);
}

function programs(root, usePi = false) {
  const env = {
    PATH: (usePi ? [join(root, piBin), '/usr/bin', '/bin'] : ['/usr/bin', '/bin']).join(delimiter),
    HOME: join(root, '.browser-fixture'),
    TMPDIR: join(root, '.browser-fixture'),
    LC_ALL: 'C',
    GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1',
    GIT_ALLOW_PROTOCOL: '', GIT_TERMINAL_PROMPT: '0', GIT_OPTIONAL_LOCKS: '0',
    SDD_BROWSER_ROOT: root,
  };
  async function command(file, args, { code = 0, cwd = root } = {}) {
    try {
      const { stdout } = await exec(file, args, { cwd, env, timeout: 30_000 });
      if (code === 0) return stdout;
      throw new Error(`Expected exit ${code}, got 0.`);
    } catch (error) {
      if (code !== 0 && error.code === code) return error.stdout;
      // Do not echo command output, the environment or diagnostics from arbitrary input paths.
      const detail = typeof error.code === 'number' ? `exit ${error.code}` : error.signal || error.code || error.message;
      const operation = file === sdd ? `sdd ${args.slice(0, 2).join(' ')}` : `git ${args[2]}`;
      throw new Error(`${operation} failed (${detail}).`);
    }
  }
  return {
    git: (args, cwd) => command('git', ['-c', 'core.hooksPath=/dev/null', ...args], { cwd }),
    sdd: (args, code) => command(sdd, args, { code }),
  };
}

function document(text) {
  try { return JSON.parse(text); } catch { throw new Error('Expected fixture JSON.'); }
}

async function readGate(root, cli) {
  const result = document(await cli.sdd(['gate', 'show', change, step, '--json']));
  const gate = result.gates?.[0];
  requireFixture(result.root === root && result.gates?.length === 1 && gate.change === change && gate.step === step &&
    Number.isSafeInteger(gate.attempt) && hash.test(gate.post), `Expected the saved ${change}/${step} gate.`);
  return gate;
}

async function readRun(root, cli, id, name = change) {
  const result = document(await cli.sdd(['run', 'show', id, '--json']));
  const run = result.run;
  requireFixture(result.root === root && run?.id === id && run.change === name && run.step === step && run.agent === 'pi' &&
    run.attempt === 1 && run.state === 'pending' && run.gatePending === true && hash.test(run.post) &&
    run.checks?.fast?.state === 'passed', `Expected a saved Pi run for ${name}/${step}.`);
  return run;
}

async function runStep(root, cli, name) {
  const result = document(await cli.sdd(['step', 'run', name, step, '--agent', 'pi', '--timeout', '15s', '--json'], gatePendingExit));
  requireFixture(runId.test(result.run?.id), `sdd did not produce a saved fixture run for ${name}/${step}.`);
  return readRun(root, cli, result.run.id, name);
}

async function seedHistory(root, cli, run) {
  const stepRuns = [{ change, id: run.id }];
  for (const name of historySteps) {
    const saved = await runStep(root, cli, name);
    stepRuns.push({ change: name, id: saved.id });
  }
  const chains = [];
  for (const name of historyFeatures) {
    const address = `${name}/search`;
    const result = document(await cli.sdd(['chain', 'run', address, '--agent', 'pi', '--timeout', '15s', '--json'], gatePendingExit));
    const chain = result.chains?.[0];
    requireFixture(result.root === root && result.chains?.length === 1 && chain.address === address &&
      runId.test(chain.id) && chain.state === 'pending', `Expected a saved pending chain for ${address}.`);
    chains.push({ address, id: chain.id });
  }
  return { stepRuns, chains };
}

async function prepare(root, withHistory) {
  requireFixture((await readdir(root)).length === 0, 'prepare requires an existing empty directory.');
  // First exclusive creation also excludes a concurrent prepare.
  await mkdir(join(root, '.browser-fixture'), { mode: 0o700 });
  for (const [name, data] of Object.entries(withHistory ? { ...seedFiles, ...historyFiles } : seedFiles)) {
    await createFile(root, name, data);
  }
  await createFile(root, `${piBin}/pi`, pi, 0o700);
  const cli = programs(root, true);
  await cli.git(['init', '--quiet', '--template=', '--initial-branch=main']);
  await checkedPath(root, '.git', 'directory');
  requireFixture(await cli.git(['rev-parse', '--show-toplevel']) === `${root}\n`, 'Git did not initialize the fixture root.');
  await cli.git(['config', 'user.name', 'Browser Fixture']);
  await cli.git(['config', 'user.email', 'fixture@example.invalid']);
  await cli.git(['add', '--', '.']);
  await cli.git(['commit', '--quiet', '--no-gpg-sign', '-m', 'Browser fixture baseline']);
  const head = (await cli.git(['rev-parse', 'HEAD'])).trim();
  requireFixture(hash.test(head), 'Git did not produce a fixture baseline.');
  const run = await runStep(root, cli, change);
  const history = withHistory ? await seedHistory(root, cli, run) : undefined;
  const gate = await readGate(root, cli);
  requireFixture(gate.state === 'pending' && gate.attempt === run.attempt && gate.pre === run.pre && gate.post === run.post &&
    gate.checks?.fast === 'passed' && gate.files?.some(file => file.path === artifact), 'The initial gate does not match the passing Pi run.');
  await createFile(root, marker, `${JSON.stringify({ type: 'dsh-panel-browser-fixture', version: 2, root, head, runId: run.id })}\n`, 0o600);
  return { gate, run, history };
}

async function identity(root, cli) {
  const file = await openFixtureFile(root, marker, constants.O_RDONLY).catch(() => null);
  requireFixture(file !== null, 'No browser fixture marker; use prepare on an empty directory.');
  let data;
  try { data = document(await file.readFile('utf8')); } finally { await file.close(); }
  requireFixture(data?.type === 'dsh-panel-browser-fixture' && data.version === 2 && data.root === root &&
    hash.test(data.head) && runId.test(data.runId), 'Invalid browser fixture marker.');
  await checkedPath(root, '.git', 'directory');
  await checkedPath(root, '.git/config', 'file');
  const top = await cli.git(['rev-parse', '--show-toplevel']);
  const head = (await cli.git(['rev-parse', 'HEAD'])).trim();
  requireFixture(top === `${root}\n` && head === data.head, 'The fixture Git root or baseline changed.');
  return data.runId;
}

async function refresh(root, cli, runId) {
  // Serialize refresh calls without introducing a file into the Git snapshot.
  await checkedPath(root, dirname(lock), 'directory');
  await mkdir(join(root, lock)).catch(error => {
    if (error.code === 'EEXIST') throw new Error('A fixture refresh is already in progress.');
    throw error;
  });
  try {
    const gate = await readGate(root, cli);
    const run = await readRun(root, cli, runId);
    requireFixture(gate.state === 'pending' && gate.attempt === run.attempt && gate.pre === run.pre,
      `Only the original pending ${change}/${step} attempt can be refreshed.`);
    const cwd = await checkedPath(root, worktree, 'directory');
    await checkedPath(root, `${worktree}/.git`, 'file');
    const common = await cli.git(['rev-parse', '--path-format=absolute', '--show-toplevel', '--git-common-dir'], cwd);
    requireFixture(common === `${cwd}\n${join(root, '.git')}\n`, 'The demo worktree no longer belongs to this fixture.');
    const previous = await cli.git(['show', `${gate.post}:${artifact}`]);
    const file = await openFixtureFile(root, output, constants.O_RDWR | constants.O_APPEND);
    try {
      const text = await file.readFile('utf8');
      requireFixture(text === previous && text.startsWith(initialResult) &&
        text.slice(initialResult.length).split(refreshLine).every(part => part === ''), 'The fixture output changed outside refresh.');
      await file.writeFile(refreshLine);
    } finally {
      await file.close();
    }
    await cli.sdd(['step', 'finish', change, step]);
    const updated = await readGate(root, cli);
    requireFixture(updated.state === 'pending' && updated.attempt === gate.attempt && updated.pre === gate.pre && updated.post !== gate.post,
      'Refresh did not advance the pending gate post.');
    return { gate: updated, run, previousPost: gate.post };
  } finally {
    await rmdir(await checkedPath(root, lock, 'directory'));
  }
}

async function main([action, input, ...extra]) {
  const withHistory = action === 'prepare' && extra.length === 1 && extra[0] === '--history';
  requireFixture(['prepare', 'refresh', 'status'].includes(action) && input && (extra.length === 0 || withHistory), usage);
  const root = await canonicalRoot(input);
  await access(sdd, constants.X_OK).catch(() => { throw new Error('Missing executable bin/sdd; build it with make build first.'); });
  let result;
  if (action === 'prepare') {
    result = await prepare(root, withHistory);
  } else {
    const cli = programs(root);
    const id = await identity(root, cli);
    result = action === 'refresh' ? await refresh(root, cli, id) : { gate: await readGate(root, cli), run: await readRun(root, cli, id) };
  }
  const { gate, run, previousPost, history } = result;
  console.log(JSON.stringify({ action, root, feature, output, change, step,
    attempt: gate.attempt, state: gate.state, post: gate.post, previousPost, fast: gate.checks?.fast ?? null,
    runId: run.id, runPost: run.post, runFast: run.checks.fast.state, history }));
}

main(process.argv.slice(2)).catch(error => {
  console.error(`browser fixture: ${typeof error.code === 'string' ? error.code : error.message}`);
  process.exitCode = 1;
});
