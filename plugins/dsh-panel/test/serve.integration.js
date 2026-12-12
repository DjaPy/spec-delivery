import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { test } from 'node:test';
import { SddConnection } from '../transport.js';

const binary = fileURLToPath(new URL('../../../bin/sdd', import.meta.url));

test('клиент читает feature по stdio настоящего sdd', { timeout: 10_000 }, async () => {
  const root = await mkdtemp(join(tmpdir(), 'sdd-panel-'));
  try {
    for (const dir of ['openspec/changes/demo', 'features/mail']) await mkdir(join(root, dir), { recursive: true });
    await writeFile(join(root, 'openspec/changes/demo/tasks.md'), '## 1. Шаг\n\n- [ ] Проверить\n');
    await writeFile(join(root, 'features/mail/context.md'), 'Пользователь ищет письмо.\n');
    await writeFile(join(root, 'features/mail/tasks.md'), '- [ ] demo - Сделать поиск deps: none\n');
    const child = spawn(binary, ['serve', '--stdio'], { cwd: root, stdio: ['pipe', 'pipe', 'pipe'] });
    const done = once(child, 'exit').then(([exitCode, signal]) => ({ exitCode, signal }));
    const rpc = new SddConnection({ stdin: child.stdin, stdout: child.stdout, stderr: child.stderr, done });
    try {
      const hello = await rpc.request('initialize', { protocol: 2 }, { signal: AbortSignal.timeout(4_000) });
      assert.equal(hello.protocol, 2);
      assert.ok(hello.methods.includes('project/context'));
      await assert.rejects(rpc.request('project/context', {}, { signal: AbortSignal.timeout(4_000) }), {
        code: -32004, data: { kind: 'scope-unavailable' },
      });
      const features = await rpc.request('feature/status', { name: 'mail' }, { signal: AbortSignal.timeout(4_000) });
      assert.equal(features.root, hello.root);
      assert.equal(features.features[0].context.trim(), 'Пользователь ищет письмо.');
      assert.equal(features.features[0].rows[0].change, 'demo');
      const status = await rpc.request('status', { change: 'demo' }, { signal: AbortSignal.timeout(4_000) });
      assert.equal(status.changes[0].name, 'demo');
      assert.equal(status.changes[0].sections.length, 1);
    } finally {
      rpc.close();
      assert.deepEqual(await done, { exitCode: 0, signal: null });
    }
  } finally {
    // mkdtemp returns its own absolute child; cleanup never touches the project.
    if (root.startsWith(join(tmpdir(), 'sdd-panel-'))) await rm(root, { recursive: true, force: true });
  }
});
