import { randomUUID } from 'node:crypto';
import { isAbsolute } from 'node:path';
import { PanelError, confirmSddExit, sessionTarget, spawnSdd, stopSdd } from './process.js';
import { SddConnection } from './transport.js';

const parts = { changes: 'status', features: 'feature/status', gates: 'gate/list', runs: 'run/list' };
const events = new Set(['state/changed', 'gate/pending', 'run/progress']);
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

  async function acquire(session, signal) {
    const id = session.id;
    for (;;) {
      signal.throwIfAborted();
      if (disposed) throw new PanelError('disconnected', 'Панель SDD выгружена.');
      if (ctx.agents.get(id)?.session !== session) {
        throw new PanelError('session-changed', 'Сессия панели больше не активна.');
      }
      const target = sessionTarget(ctx, session);
      let entry = entries.get(id);
      if (entry && (entry.key !== target.key || entry.session !== session)) {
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
      const lease = await acquire(session, signal);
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
  const invalidate = () => {
    version++;
    dirty = true;
    for (const listener of [...listeners]) listener();
  };

  const process = spawnSdd(ctx, executable, target, lifetime.signal);
  let rpc;
  const initialized = process.then(async handle => {
    rpc = new SddConnection(handle);
    rpc.onNotification(({ method }) => {
      if (events.has(method)) invalidate();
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

  return {
    uses: 0,
    key: target.key,
    session,
    generation,
    invalidateTarget,
    get version() { return version; },
    listen(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    async mutate(method, params, admission) {
      const { rpc, root, methods } = await abortable(initialized, admission);
      checkTarget();
      admission.throwIfAborted();
      if (!methods.has(method)) {
        throw new PanelError('method-unavailable', 'Этот бинарь sdd не поддерживает выбранное действие.');
      }
      try {
        await readGateScope(rpc, root, deadline(AbortSignal.any([admission, lifetime.signal])));
      } catch (error) {
        checkTarget();
        admission.throwIfAborted();
        invalidate();
        throw error;
      }
      checkTarget();
      admission.throwIfAborted();
      try {
        const result = await rpc.request(method, params, { signal: lifetime.signal });
        checkTarget();
        requireDocumentRoot(method === 'step/run' || method === 'apply' ? result?.run : result, root);
        return result;
      } catch (error) {
        // A generic v1 error can occur after a write, for example while building the response.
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
      if (method !== 'status') {
        try {
          await readGateScope(rpc, root, current);
          if (snapshot?.state.gates === null && !dirty && !pending) invalidate();
        } catch (error) {
          checkTarget();
          signal.throwIfAborted();
          if (snapshot?.state.gates != null) invalidate();
          throw error;
        }
        checkTarget();
      }
      const doc = await rpc.request(method, params, { signal: current });
      checkTarget();
      return requireDocumentRoot(doc, root);
    },
    async read() {
      checkTarget();
      if (!pending && dirty) {
        dirty = false;
        const revision = version;
        pending = initialized.then(async ({ rpc, root }) => {
          const state = await readOverview(rpc, root, target, lifetime.signal);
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
    value = await rpc.request('initialize', { protocol: 1 }, { signal: waiting });
  } catch (error) {
    if (error?.code === 'ABORT_ERR' && timeout.aborted && error.cause === timeout.reason) {
      throw new PanelError('initialize-timeout', `sdd не ответил на initialize за ${timeoutMs / 1_000} с.`, { cause: error });
    }
    throw error;
  }
  if (value?.protocol !== 1 || !isAbsoluteRoot(value.root) || !Array.isArray(value.methods)
      || !Object.values(parts).every(method => value.methods.includes(method))) {
    throw new PanelError('protocol-version', 'Бинарь sdd не поддерживает нужные методы протокола 1.');
  }
  return value;
}

function isAbsoluteRoot(root) {
  return typeof root === 'string' && isAbsolute(root) && !root.includes('\0');
}

function requireDocumentRoot(doc, root) {
  if (doc?.schema !== 1 || doc.root !== root) {
    throw new PanelError('response-schema', 'Некорректная схема или корень в ответе sdd.');
  }
  return doc;
}

async function readGateScope(rpc, root, signal) {
  // v1 uses the Git root for gates and runs, but run/list has no root of its own.
  // Compare the roots on every sensitive request; same root does not attribute individual records.
  const unverified = 'Не удалось подтвердить корень Git через gate/list. Гейты, прогоны и действия недоступны.';
  let doc;
  try {
    doc = await rpc.request(parts.gates, {}, { signal });
  } catch (cause) {
    throw new PanelError('scope-unverified', unverified, { cause });
  }
  if (doc?.schema !== 1 || !isAbsoluteRoot(doc.root) || !Array.isArray(doc.gates)) {
    throw new PanelError('scope-unverified', unverified);
  }
  if (doc.root !== root) {
    throw new PanelError('scope-mismatch', 'Корень Git не совпадает с корнем проекта OpenSpec. Гейты, прогоны и действия недоступны в этом подключении.');
  }
  return doc;
}

async function readOverview(rpc, root, target, signal) {
  const issues = [];
  const issue = (part, error) => {
    const code = String(error?.data?.sddCode ?? error?.data?.kind ?? error?.code ?? 'read-failed');
    issues.push({ part, code, message: error?.message ?? 'Не удалось прочитать состояние SDD.' });
  };
  const read = async (part, validate) => {
    try {
      return validate(await rpc.request(parts[part], {}, { signal: deadline(signal) }));
    } catch (error) {
      issue(part, error);
      const partial = part === 'features' ? error?.data?.partial : undefined;
      return partial?.schema === 1 && partial.root === root ? partial : null;
    }
  };
  const readExecution = async () => {
    let gates;
    try {
      gates = await readGateScope(rpc, root, deadline(signal));
    } catch (error) {
      issue('gates', error);
      issue('runs', error);
      return { gates: null, runs: null };
    }
    const runs = await read('runs', doc => {
      if (doc?.schema !== 1 || !Array.isArray(doc.runs) || (doc.root !== undefined && doc.root !== root)) {
        throw new PanelError('response-schema', 'Некорректная схема или корень в ответе sdd.');
      }
      return doc;
    });
    return { gates, runs };
  };
  const [changes, features, { gates, runs }] = await Promise.all([
    read('changes', doc => requireDocumentRoot(doc, root)),
    read('features', doc => requireDocumentRoot(doc, root)),
    readExecution(),
  ]);
  signal.throwIfAborted();
  return { root, writable: gates !== null && target.policy.mode !== 'read-only', changes, features, gates, runs, issues };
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
