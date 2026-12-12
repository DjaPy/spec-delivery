import assert from 'node:assert/strict';
import { execFile, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { constants } from 'node:fs';
import { access, mkdir, mkdtemp, readFile, realpath, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { basename, dirname, join } from 'node:path';
import { PassThrough } from 'node:stream';
import { setTimeout as delay } from 'node:timers/promises';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

const exec = promisify(execFile);

export async function waitUntil(read, description) {
  const signal = AbortSignal.timeout(8_000);
  while (!signal.aborted) {
    const value = await read();
    if (value) return value;
    await delay(25, undefined, { signal }).catch(() => {});
  }
  assert.fail(`Не дождались: ${description}`);
}

// Uses the real sdd and a deterministic pi, without credentials or processes from the working profile.
export async function liveFixture(t) {
  const bin = fileURLToPath(new URL('../../../bin/sdd', import.meta.url));
  await access(bin, constants.X_OK).catch(cause => {
    throw new Error('Для сквозной проверки сначала соберите bin/sdd: make build.', { cause });
  });
  const tempBase = await realpath(tmpdir());
  const directory = await mkdtemp(join(tempBase, 'dsh-panel-test-'));
  const release = join(directory, 'release');
  const started = join(directory, 'started');
  const fail = join(directory, 'fail');
  const agentDir = join(directory, 'bin');
  const processes = [];
  t.after(async () => {
    await writeFile(release, '');
    for (const proc of processes) {
      proc.resumeOutput();
      proc.stdin.end();
      if (!await proc.waitForExit(AbortSignal.timeout(3_000))) {
        proc.terminate();
        assert.ok(await proc.waitForExit(AbortSignal.timeout(3_000)), 'Не удалось остановить тестовый sdd');
      }
    }
    assert.equal(dirname(directory), tempBase);
    assert.match(basename(directory), /^dsh-panel-test-[a-zA-Z0-9]+$/);
    await rm(directory, { recursive: true, force: true });
  });
  await mkdir(agentDir);
  const env = {
    PATH: `${agentDir}:/usr/bin:/bin`,
    LC_ALL: 'C',
    GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_SYSTEM: '/dev/null',
    SDD_FIXTURE_RELEASE: release, SDD_FIXTURE_STARTED: started, SDD_FIXTURE_FAIL: fail,
  };
  await writeFile(join(agentDir, 'pi'), `#!/bin/sh
if [ "$1" = "--version" ]; then printf '0.84.2\n'; exit; fi
printf 'результат исполнителя\n' > a.txt
if [ "$(basename "$PWD")" = messages ] && [ -f ../feed/identity.txt ] && [ -f ../../libs/shared.txt ]; then
  printf 'правка соседа\n' >> ../feed/identity.txt
  printf 'правка библиотеки\n' >> ../../libs/shared.txt
fi
printf 'прогон\n' >> "$SDD_FIXTURE_STARTED"
while [ ! -f "$SDD_FIXTURE_RELEASE" ]; do sleep 0.05; done
if [ -f "$SDD_FIXTURE_FAIL" ]; then exit 7; fi
`, { mode: 0o700 });

  const command = async (file, argv, cwd) => {
    const { stdout } = await exec(file, argv, { cwd, env, timeout: 8_000 });
    return stdout;
  };
  const roots = new Set();
  async function seedProject(name, gitRoot, projectPath, change, { complete = false } = {}) {
    const root = join(gitRoot, projectPath);
    const feature = `${name}-feature`;
    const registry = `- [ ] ${change} - Сделать поиск deps: later\n- [ ] later - Добавить фильтры deps: none\n`;
    const registryPath = join(root, 'features', feature, 'tasks.md');
    const key = createHash('sha256').update(projectPath).digest('hex');
    const worktree = join(gitRoot, '.sdd', 'projects-v2', key, 'wt', change);
    const worktreeProject = join(worktree, projectPath);
    const mark = complete ? 'x' : ' ';
    const files = {
      'identity.txt': `${name}\n`,
      [`features/${feature}/context.md`]: `# ${name}\n\nСотрудники ищут письма по теме.\n`,
      [`features/${feature}/tasks.md`]: registry,
      [`openspec/changes/${change}/proposal.md`]: '## Mode\n\ninteractive\n',
      [`openspec/changes/${change}/tasks.md`]: `## 1. Поиск\n\n- [${mark}] Добавить поиск\n\n## Review\n\n- [${mark}] Проверить поиск\n`,
      'openspec/config.yaml': 'schema: spec-driven\n',
      'sdd.yaml': "checks:\n  fast:\n    - { name: smoke, run: 'true' }\n" + (complete ? "  full:\n    - { name: smoke, run: 'true' }\n" : ''),
    };
    for (const [name, content] of Object.entries(files)) {
      const path = join(root, name);
      await mkdir(dirname(path), { recursive: true });
      await writeFile(path, content);
    }
    roots.add(root);
    const cli = (...args) => command(bin, args, root);
    return {
      root, change, feature, worktree, worktreeProject, registry, registryPath, cli,
      json: async (...args) => JSON.parse(await cli(...args, '--json')),
      reportPath: join(worktreeProject, 'openspec', 'changes', change, 'report.md'),
    };
  }

  async function commitFixture(root) {
    await command('git', ['init', '--quiet', '--template='], root);
    await command('git', ['config', 'user.name', 'Fixture'], root);
    await command('git', ['config', 'user.email', 'fixture@example.invalid'], root);
    await command('git', ['add', '.'], root);
    await command('git', ['commit', '-qm', 'Фикстура'], root);
  }

  async function project(name, options) {
    const gitRoot = join(directory, name);
    const seeded = await seedProject(name, gitRoot, '.', 'demo', options);
    await commitFixture(gitRoot);
    return seeded;
  }

  async function historyProject(name) {
    const root = join(directory, name);
    await mkdir(root);
    const script = fileURLToPath(new URL('./browser-fixture.mjs', import.meta.url));
    // Its Pi supports both real chain links and the local reviewer; reuse the same fixture as the browser cases.
    const { stdout } = await exec(process.execPath, [script, 'prepare', root, '--history'], {
      cwd: root, env: { ...env, ELECTRON_RUN_AS_NODE: '1' }, timeout: 80_000,
    });
    roots.add(root);
    return { root, history: JSON.parse(stdout).history,
      json: async (...args) => JSON.parse(await command(bin, [...args, '--json'], root)) };
  }

  async function monorepo() {
    const gitRoot = join(directory, 'monorepo');
    const messages = await seedProject('messages', gitRoot, 'projects/messages', 'search');
    const feed = await seedProject('feed', gitRoot, 'projects/feed', 'search');
    await mkdir(join(gitRoot, 'libs'));
    await writeFile(join(gitRoot, 'libs', 'shared.txt'), 'общий код\n');
    await commitFixture(gitRoot);
    return { gitRoot, messages, feed };
  }

  const subprocess = {
    async resolveExecutable(command) {
      assert.equal(command, bin);
      return bin;
    },
    spawn(spec) {
      assert.deepEqual(spec.argv, [bin, 'serve', '--stdio']);
      assert.ok(roots.has(spec.cwd));
      assert.deepEqual(spec.stdio, { stdin: 'pipe', stdout: 'pipe', stderr: 'pipe' });
      const child = spawn(bin, spec.argv.slice(1), { cwd: spec.cwd, stdio: 'pipe', env });
      const stdin = new PassThrough(), stdout = new PassThrough();
      const sent = [];
      stdin.on('data', chunk => sent.push(chunk));
      stdin.pipe(child.stdin);
      child.stdin.on('error', error => stdin.destroy(error));
      child.stdout.pipe(stdout);
      let spawnError;
      child.on('error', error => { spawnError = error; });
      const done = new Promise((resolve, reject) => {
        child.once('close', (exitCode, signal) => spawnError ? reject(spawnError) : resolve({ exitCode, signal }));
      });
      const proc = {
        cwd: spec.cwd, stdin, stdout, stderr: child.stderr, done,
        requests: method => Buffer.concat(sent).toString('utf8').split(`"method":${JSON.stringify(method)}`).length - 1,
        terminate: () => child.kill('SIGKILL'),
        async waitForExit(signal) {
          if (signal?.aborted) return false;
          const aborted = Promise.withResolvers();
          const stop = () => aborted.resolve(false);
          signal?.addEventListener('abort', stop, { once: true });
          try {
            return await Promise.race([done.then(() => true), aborted.promise]);
          } finally {
            signal?.removeEventListener('abort', stop);
          }
        },
        // Block only response delivery; the operation in the child process keeps running.
        holdOutput() { child.stdout.unpipe(stdout); child.stdout.pause(); },
        resumeOutput() { child.stdout.resume(); },
        disconnect() { stdout.destroy(); child.stdout.resume(); },
      };
      processes.push(proc);
      return proc;
    },
  };
  return {
    bin, processes, project, historyProject, monorepo, subprocess,
    release: () => writeFile(release, ''),
    releaseWithFailure: async () => { await writeFile(fail, ''); await writeFile(release, ''); },
    executions: async () => (await readFile(started, 'utf8').catch(error => {
      if (error.code !== 'ENOENT') throw error;
      return '';
    })).split('\n').filter(Boolean).length,
  };
}
