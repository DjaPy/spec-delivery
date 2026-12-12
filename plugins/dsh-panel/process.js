import { isAbsolute } from 'node:path';

const graceMs = 8_000;

export class PanelError extends Error {
  constructor(code, message, options) {
    super(message, options);
    this.name = 'PanelError';
    this.code = code;
  }
}

export function sessionTarget(ctx, session) {
  const cwd = ctx.workingDirectory.get(session);
  // An already-running process cannot lose optional grants when they are revoked.
  const { additionalWritableRoots: _grants, ...policy } = ctx.sandboxPolicy.resolve({ session });
  if (typeof cwd !== 'string' || !isAbsolute(cwd) || cwd.includes('\0')) {
    throw new PanelError('cwd-unavailable', 'Для сессии не определён рабочий каталог.');
  }
  if (!['read-only', 'workspace-write', 'danger-full-access'].includes(policy.mode)) {
    throw new PanelError('policy-unavailable', 'Неизвестная политика доступа сессии.');
  }
  // The process keeps its policy snapshot. A policy change requires a new process.
  const key = JSON.stringify([session.id, cwd, policy.mode, policy.workspaceRoot]);
  return { sessionId: session.id, cwd, policy, key };
}

export async function spawnSdd(ctx, executable, target, signal) {
  signal.throwIfAborted();
  let bin;
  try {
    bin = await ctx.subprocess.resolveExecutable(executable, undefined, signal);
  } catch (cause) {
    signal.throwIfAborted();
    throw new PanelError('sdd-not-found', 'Не удалось найти исполняемый файл sdd.', { cause });
  }
  let argv = [bin, 'serve', '--stdio'];
  if (target.policy.mode !== 'danger-full-access') {
    const confined = await ctx.sandbox.confine(argv, target.policy, signal);
    if (confined.enforcement !== 'full') {
      throw new PanelError('sandbox-unavailable', 'Host не может применить политику сессии к процессу sdd.');
    }
    argv = confined.argv;
  }
  signal.throwIfAborted();
  return ctx.subprocess.spawn({
    argv, cwd: target.cwd, graceMs,
    stdio: { stdin: 'pipe', stdout: 'pipe', stderr: 'pipe' },
  });
}

export async function stopSdd(handle) {
  // EOF lets sdd save the interrupted run record; send a signal only if exit is unconfirmed.
  handle.stdin?.end();
  if (await waitForExit(handle, graceMs).catch(() => false)) return;
  handle.terminate();
  await confirmSddExit(handle, graceMs);
}

export async function confirmSddExit(handle, timeout = 1_000) {
  let cause;
  try {
    if (await waitForExit(handle, timeout)) return;
  } catch (error) {
    cause = error;
  }
  throw new PanelError('shutdown-timeout', 'Завершение группы процессов sdd не подтверждено. Повторите подключение позже.', { cause });
}

async function waitForExit(handle, timeout) {
  const signal = AbortSignal.timeout(timeout);
  try {
    return await handle.waitForExit(signal) === true;
  } catch (error) {
    if (signal.aborted) return false;
    throw error;
  }
}
