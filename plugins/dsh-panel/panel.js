import { randomUUID } from 'node:crypto';
import { isAbsolute, win32 } from 'node:path';
import { PanelError, confirmSddExit, sessionTarget, spawnSdd, stopSdd, writeRestriction } from './process.js';
import { validArtifactResponse, validExecutionResponse } from './response.js';
import { SddConnection } from './transport.js';

const parts = { changes: 'status', features: 'feature/status', gates: 'gate/list', runs: 'run/list' };
const subjectEvents = new Set(['gate/pending', 'run/progress']);
const decisions = new Map([['accept', 'gate/accept'], ['refine', 'gate/refine'], ['rollback', 'gate/rollback'], ['comment', 'gate/comment']]);
const timeoutMs = 12_000;
const processScopes = new WeakMap();

export function createPanel(ctx, executable) {
  const host = ctx.root ?? ctx;
  let scope = processScopes.get(host);
  if (!scope) {
    scope = { active: new Map(), stopping: new Map() };
    processScopes.set(host, scope);
  }
  const { active, stopping } = scope;
  const entries = new Map();
  const owner = Symbol();
  let disposed = false;

  ctx.on('session/event', (session, event) => {
    if (event.type !== 'working-directory/change' && event.type !== 'sandbox/mode') return;
    const entry = entries.get(session.id);
    if (entry?.session === session) entry.invalidateTarget();
  });
  ctx.on('agent/disposed', ({ agent }) => {
    const entry = entries.get(agent.id);
    if (entry?.session === agent.session) entry.close();
  });

  function trackStop(id, record, pending) {
    record.pending = pending;
    stopping.set(id, record);
    void pending.then(() => {
      if (stopping.get(id) === record) stopping.delete(id);
    }, () => { record.pending = undefined; });
    return pending;
  }

  async function acquire(session, signal, restartLost = false) {
    const id = session.id;
    for (;;) {
      signal.throwIfAborted();
      if (disposed) throw new PanelError('disconnected', 'Панель SDD выгружена.');
      if (ctx.agents.get(id)?.session !== session) {
        throw new PanelError('session-changed', 'Сессия панели больше не активна.');
      }
      const target = sessionTarget(ctx, session);
      let entry = entries.get(id);
      if (entry && (entry.key !== target.key || entry.session !== session || (restartLost && entry.scopeLost))) {
        entry.close();
        entry = undefined;
      }
      const previous = stopping.get(id);
      if (previous) {
        // After failed shutdown, keep only its handle and recheck on demand. No background waiter.
        const pending = previous.pending ?? trackStop(id, previous, confirmSddExit(previous.handle));
        await abortable(pending, signal);
        continue;
      }
      if (!entry) {
        if (active.has(id)) throw new PanelError('busy', 'Предыдущая панель этой сессии ещё работает.');
        entry = createEntry(ctx, executable, session, target, (record, pending) => {
          if (entries.get(id) === entry) entries.delete(id);
          if (active.get(id) === entry) active.delete(id);
          record.owner = owner;
          trackStop(id, record, pending);
        });
        entries.set(id, entry);
        active.set(id, entry);
      }
      return retain(entry);
    }
  }

  function retain(entry) {
    entry.uses++;
    let released = false;
    return {
      entry,
      release() {
        if (released) return;
        released = true;
        if (--entry.uses === 0) entry.close();
      },
    };
  }

  const readDetail = async (session, method, params, signal) => {
    signal.throwIfAborted();
    const lease = await acquire(session, signal);
    try {
      return await lease.entry.detail(method, params, signal);
    } finally {
      lease.release();
    }
  };

  async function mutate(session, generation, method, params, signal) {
    signal.throwIfAborted();
    const target = sessionTarget(ctx, session);
    const entry = entries.get(session.id);
    if (entry && (entry.key !== target.key || entry.session !== session)) entry.invalidateTarget();
    if (disposed || !entry || entry.session !== session || entry.key !== target.key || entry.generation !== generation) {
      throw new PanelError('stale-generation', 'Подключение изменилось. Обновите данные и подтвердите действие заново.');
    }
    if (target.policy.mode === 'read-only') {
      throw new PanelError('read-only', 'Режим сессии запрещает запуск и решения гейта.');
    }
    // The Host holds the lease until the request settles, even if the tab closes.
    const lease = retain(entry);
    const pending = entry.mutate(method, params, signal).finally(lease.release);
    return abortable(pending, signal);
  }

  return {
    run: (session, generation, input, signal) => mutate(session, generation, input.step === undefined ? 'apply' : 'step/run', input, signal),
    decide(session, generation, input, signal) {
      const { action, ...params } = input;
      const method = decisions.get(action);
      if (!method) throw new PanelError('invalid-action', 'Неизвестное действие гейта.');
      return mutate(session, generation, method, params, signal);
    },
    readChange: (session, change, signal) => readDetail(session, 'status', { change }, signal),
    readGate: (session, change, step, signal) => readDetail(session, 'gate/show', { change, step }, signal),
    readRun: (session, id, signal) => readDetail(session, 'run/show', { id }, signal),
    async overview(session, signal) {
      signal.throwIfAborted();
      const lease = await acquire(session, signal);
      try {
        signal.throwIfAborted();
        const { state } = await abortable(lease.entry.read(), signal);
        return state;
      } finally {
        lease.release();
      }
    },
    async *watch(session, signal) {
      signal.throwIfAborted();
      const lease = await acquire(session, signal, true);
      const { entry } = lease;
      let version = -1;
      try {
        while (!signal.aborted) {
          const { state, revision } = await abortable(entry.read(), signal);
          if (revision !== version) {
            version = revision;
            yield state;
          } else {
            await changed(entry, revision, signal);
          }
        }
      } finally {
        lease.release();
      }
    },
    async dispose() {
      disposed = true;
      for (const entry of [...entries.values()]) entry.close();
      // A replacement mounted on this Host must still wait for our old process group.
      await Promise.allSettled([...stopping.values()].filter(record => record.owner === owner).map(record => record.pending));
    },
  };
}

function createEntry(ctx, executable, session, target, forget) {
  const lifetime = new AbortController();
  const generation = randomUUID();
  const listeners = new Set();
  let version = 0;
  let dirty = true;
  let snapshot;
  let pending;
  let stopping;
  let failure;
  let scope;
  let scopeLoss;
  const invalidate = () => {
    version++;
    dirty = true;
    for (const listener of [...listeners]) listener();
  };

  const process = spawnSdd(ctx, executable, target, lifetime.signal);
  let rpc;
  const initialized = process.then(async handle => {
    rpc = new SddConnection(handle);
    rpc.onNotification(({ method, params }) => {
      if (method === 'state/changed' || (!scopeLoss && scope && subjectEvents.has(method) && params?.scopeId === scope.scopeId)) invalidate();
    });
    rpc.onClose(error => {
      failure = error;
      close();
    });
    try {
      const hello = await handshake(rpc, lifetime.signal);
      return { rpc, root: hello.root, methods: new Set(hello.methods) };
    } catch (error) {
      if (failure) {
        const exit = await abortable(handle.done, AbortSignal.timeout(500)).catch(() => null);
        if (exit?.exitCode === 10) {
          throw new PanelError('no-project', 'В каталоге сессии и его родителях нет проекта OpenSpec.');
        }
      }
      throw error;
    }
  });
  // The lease can end before the caller starts waiting for the handshake.
  initialized.catch(() => {});

  function close(reason = failure ?? new PanelError('disconnected', 'Подключение к SDD закрыто.')) {
    if (stopping) return stopping;
    const record = {};
    stopping = process.then(handle => {
      record.handle = handle;
      rpc?.close();
      return stopSdd(handle);
    }, () => {});
    forget(record, stopping);
    lifetime.abort(reason);
    invalidate();
    stopping.catch(() => {});
    return stopping;
  }

  function checkTarget() {
    lifetime.signal.throwIfAborted();
    if (sessionTarget(ctx, session).key !== target.key || ctx.agents.get(session.id)?.session !== session) {
      const reason = new PanelError('session-changed', 'Каталог или разрешения сессии изменились. Подключитесь заново.');
      close(reason);
      throw reason;
    }
  }

  function invalidateTarget() {
    try {
      checkTarget();
    } catch (error) {
      close(error);
    }
  }

  function loseScope(cause) {
    if (!scopeLoss) {
      scopeLoss = new PanelError('scope-conflict', 'Подключение потеряло область проекта. Подключитесь заново; действие не будет повторено автоматически.', { cause });
      invalidate();
    }
    return scopeLoss;
  }

  async function scopedRequest(method, params, signal) {
    if (scopeLoss) throw scopeLoss;
    try {
      return await rpc.request(method, params, { signal });
    } catch (error) {
      if (error?.code === -32005) loseScope(error);
      throw error;
    }
  }

  async function projectScope(root, signal, refresh = false) {
    if (scopeLoss) throw scopeLoss;
    if (scope && !refresh) return scope;
    let value;
    try {
      value = await scopedRequest('project/context', {}, signal);
    } catch (error) {
      if (error?.code === -32004 || error?.code === -32005) throw error;
      if (scopeLoss) throw scopeLoss;
      throw new PanelError('scope-unavailable', 'Не удалось получить область проекта от sdd.', { cause: error });
    }
    if (scopeLoss) throw scopeLoss;
    if (!validContext(value, root)) {
      if (scope) throw loseScope();
      throw new PanelError('scope-unavailable', 'Не удалось подтвердить область проекта по ответу sdd.');
    }
    if (scope && (value.scopeId !== scope.scopeId || value.gitRoot !== scope.gitRoot || value.projectPath !== scope.projectPath)) {
      throw loseScope();
    }
    scope ??= value;
    return scope;
  }

  function scopedDocument(method, value, project, params) {
    if (scopeLoss) throw scopeLoss;
    if (value?.scopeId !== project.scopeId) throw loseScope();
    const { scopeId: _token, ...doc } = value;
    if (method === 'run/list') {
      if (doc.schema !== 1 || (doc.root !== undefined && doc.root !== project.gitRoot)) {
        throw new PanelError('response-schema', 'Некорректная схема или корень в ответе sdd.');
      }
    } else {
      requireDocumentRoot(method === 'apply' || method === 'step/run' ? doc.run : doc, project.gitRoot);
    }
    if (!validExecutionResponse(method, doc, params)) {
      throw new PanelError('response-schema', 'Некорректные данные гейта или прогона в ответе sdd.');
    }
    return doc;
  }

  async function readOverview(root) {
    const signal = lifetime.signal;
    const issues = new Map();
    const issue = (part, error) => {
      const scopeCode = error?.code === -32004 ? 'scope-unavailable' : error?.code === -32005 ? 'scope-conflict' : undefined;
      const code = String(scopeCode ?? error?.data?.sddCode ?? error?.data?.kind ?? error?.code ?? 'read-failed');
      issues.set(part, { part, code, message: error?.message ?? 'Не удалось прочитать состояние SDD.' });
    };
    const read = async (part, project) => {
      const method = parts[part];
      const current = deadline(signal);
      try {
        if (project) return scopedDocument(method, await scopedRequest(method, {}, current), project);
        return requireArtifactDocument(method, await rpc.request(method, {}, { signal: current }), root);
      } catch (error) {
        issue(part, error);
        const partial = part === 'features' ? error?.data?.partial : undefined;
        return partial?.schema === 1 && partial.root === root && validArtifactResponse(method, partial) ? partial : null;
      }
    };
    const noExecution = { gitRoot: null, gates: null, runs: null, writable: false };
    const readExecution = async () => {
      let project;
      try {
        project = await projectScope(root, deadline(signal));
      } catch (error) {
        issue('gates', error);
        issue('runs', error);
        return noExecution;
      }
      const { gitRoot } = project;
      const [gates, runs, restriction] = await Promise.all([read('gates', project), read('runs', project), writeRestriction(target.policy, gitRoot)]);
      if (restriction?.code === 'sandbox-write-blocked') issue('write', restriction);
      return { gitRoot, gates, runs, writable: gates !== null && !restriction };
    };
    const [changes, features, execution] = await Promise.all([read('changes'), read('features'), readExecution()]);
    signal.throwIfAborted();
    if (scopeLoss) {
      issue('gates', scopeLoss);
      issue('runs', scopeLoss);
      issues.delete('write');
    }
    return { root, changes, features, ...(scopeLoss ? noExecution : execution), issues: [...issues.values()] };
  }

  return {
    uses: 0,
    key: target.key,
    session,
    generation,
    invalidateTarget,
    get version() { return version; },
    get scopeLost() { return Boolean(scopeLoss); },
    listen(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    async mutate(method, params, admission) {
      const { root, methods } = await abortable(initialized, admission);
      checkTarget();
      admission.throwIfAborted();
      if (!methods.has(method)) {
        throw new PanelError('method-unavailable', 'Этот бинарь sdd не поддерживает выбранное действие.');
      }
      let project;
      try {
        const current = deadline(AbortSignal.any([admission, lifetime.signal]));
        project = await projectScope(root, current, true);
        const restriction = await writeRestriction(target.policy, project.gitRoot);
        if (restriction) throw restriction;
        const gates = await scopedRequest(parts.gates, {}, current);
        scopedDocument(parts.gates, gates, project);
      } catch (error) {
        checkTarget();
        admission.throwIfAborted();
        invalidate();
        throw error;
      }
      checkTarget();
      admission.throwIfAborted();
      try {
        const result = await scopedRequest(method, { ...params, scopeId: project.scopeId }, lifetime.signal);
        checkTarget();
        return scopedDocument(method, result, project, params);
      } catch (error) {
        if (typeof error?.code === 'number' && ![-32000, -32603].includes(error.code)) throw error;
        if (error?.code === 'SDD_BUSY') throw new PanelError('busy', 'Много ожидающих запросов SDD.', { cause: error });
        throw new PanelError('outcome-unknown', 'Не удалось подтвердить результат. Перечитайте состояние; не повторяйте действие автоматически.', { cause: error });
      } finally {
        invalidate();
      }
    },
    async detail(method, params, signal) {
      const current = deadline(AbortSignal.any([signal, lifetime.signal]));
      const { rpc, root } = await abortable(initialized, current);
      checkTarget();
      if (method === 'status') {
        const doc = await rpc.request(method, params, { signal: current });
        checkTarget();
        return requireArtifactDocument(method, doc, root);
      }
      try {
        const project = await projectScope(root, current);
        const doc = await scopedRequest(method, params, current);
        checkTarget();
        const result = scopedDocument(method, doc, project, params);
        if (snapshot?.state.gates === null && !dirty && !pending) invalidate();
        return result;
      } catch (error) {
        if (error?.code === -32004 && snapshot?.state.gates != null) invalidate();
        throw error;
      }
    },
    async read() {
      checkTarget();
      if (!pending && dirty) {
        dirty = false;
        const revision = version;
        pending = initialized.then(async ({ root }) => {
          const state = await readOverview(root);
          snapshot = { state: { ...state, generation }, revision };
        }).finally(() => { pending = undefined; });
      }
      await pending;
      checkTarget();
      return snapshot;
    },
    close,
  };
}

async function handshake(rpc, signal) {
  const timeout = AbortSignal.timeout(timeoutMs);
  const waiting = AbortSignal.any([signal, timeout]);
  let value;
  try {
    value = await rpc.request('initialize', { protocol: 2 }, { signal: waiting });
  } catch (error) {
    if (error?.code === 'ABORT_ERR' && timeout.aborted && error.cause === timeout.reason) {
      throw new PanelError('initialize-timeout', `sdd не ответил на initialize за ${timeoutMs / 1_000} с.`, { cause: error });
    }
    if (error?.code === -32602) throw incompatibleProtocol(error);
    throw error;
  }
  if (value?.protocol !== 2 || !isAbsoluteRoot(value.root) || !Array.isArray(value.methods)
      || !['project/context', ...Object.values(parts)].every(method => value.methods.includes(method))) {
    throw incompatibleProtocol();
  }
  return value;
}

function incompatibleProtocol(cause) {
  return new PanelError('protocol-version', 'Бинарь sdd не поддерживает нужные методы протокола 2. Обновите CLI и панель до совместимых версий.', { cause });
}

function isAbsoluteRoot(root) {
  return typeof root === 'string' && isAbsolute(root) && !root.includes('\0');
}

function validContext(value, root) {
  if (value?.root !== root || !isAbsoluteRoot(value.gitRoot) || typeof value.scopeId !== 'string'
      || !value.scopeId.trim() || value.scopeId.includes('\0')) return false;
  const path = value.projectPath;
  if (typeof path !== 'string' || win32.isAbsolute(path) || path.includes('\\') || path.includes('\0')) return false;
  return path === '.' || path.split('/').every(part => part && part !== '.' && part !== '..');
}

function requireDocumentRoot(doc, root) {
  if (doc?.schema !== 1 || doc.root !== root) {
    throw new PanelError('response-schema', 'Некорректная схема или корень в ответе sdd.');
  }
  return doc;
}

function requireArtifactDocument(method, doc, root) {
  requireDocumentRoot(doc, root);
  if (!validArtifactResponse(method, doc)) {
    throw new PanelError('response-schema', 'Некорректные данные изменений или продуктовых задач в ответе sdd.');
  }
  return doc;
}

function deadline(signal) {
  return AbortSignal.any([signal, AbortSignal.timeout(timeoutMs)]);
}

function changed(entry, version, signal) {
  if (entry.version !== version) return Promise.resolve();
  let remove;
  const notified = new Promise(resolve => { remove = entry.listen(resolve); });
  return abortable(notified, signal).finally(remove);
}

function abortable(promise, signal) {
  signal.throwIfAborted();
  let abort;
  const canceled = new Promise((_, reject) => {
    abort = () => reject(signal.reason);
    signal.addEventListener('abort', abort, { once: true });
  });
  return Promise.race([promise, canceled]).finally(() => signal.removeEventListener('abort', abort));
}
