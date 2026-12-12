import { RemoteError, TypertRemoteService } from '@deepseek-ai/dsh-typert-protocol';
import { createPanel } from './panel.js';
import { serviceKey } from './remote.js';

export const inject = ['agents', 'connection', 'workingDirectory', 'sandboxPolicy', 'sandbox', 'subprocess'];

export async function apply(ctx, config = {}) {
  const executable = config.executable ?? 'sdd';
  if (typeof executable !== 'string' || !executable.trim() || executable.includes('\0')) {
    throw new TypeError('Укажите имя sdd в PATH или абсолютный путь к бинарю.');
  }
  await ctx.plugin(PanelRemote, { executable });
}

export class PanelRemote extends TypertRemoteService {
  constructor(ctx, { executable }) {
    super(ctx, serviceKey);
    this.panel = createPanel(ctx, executable);
    ctx.effect(() => () => this.panel.dispose());
  }

  async overview(agent, signal) {
    const session = this.sessionFor(agent);
    try {
      return await this.panel.overview(session, signal);
    } catch (error) {
      throw remoteFailure(error, signal);
    }
  }

  async *watch(agent, signal) {
    const session = this.sessionFor(agent);
    try {
      yield* this.panel.watch(session, signal);
    } catch (error) {
      throw remoteFailure(error, signal);
    }
  }

  async readChange(agent, change, signal) {
    return this.readDetail(agent, signal, session => this.panel.readChange(session, change, signal));
  }

  async readGate(agent, change, step, signal) {
    return this.readDetail(agent, signal, session => this.panel.readGate(session, change, step, signal));
  }

  async readRun(agent, id, signal) {
    return this.readDetail(agent, signal, session => this.panel.readRun(session, id, signal));
  }

  async run(agent, generation, input, signal) {
    return this.write(agent, signal, session => this.panel.run(session, generation, input, signal));
  }

  async decide(agent, generation, input, signal) {
    return this.write(agent, signal, session => this.panel.decide(session, generation, input, signal));
  }

  async write(agent, signal, write) {
    const peer = this.ctx.invocation?.peer;
    // Browser Peer identifies the authenticated connection, not a physical user gesture.
    if (peer?.interactions !== 'answer' || peer !== this.ctx.connection.browserPeer) {
      throw new RemoteError('sdd-panel/access-denied', 'Запуск и решение доступны только из подключённого браузера DSH.', {});
    }
    return this.readDetail(agent, signal, write);
  }

  async readDetail(agent, signal, read) {
    const session = this.sessionFor(agent);
    try {
      return await read(session);
    } catch (error) {
      throw remoteFailure(error, signal);
    }
  }

  sessionFor(agent) {
    const peer = this.ctx.invocation?.peer;
    if (peer?.principal.kind !== 'owner') {
      throw new RemoteError('sdd-panel/access-denied', 'Панель доступна только владельцу сессии.', {});
    }
    const session = agent.session;
    if (!session || session.id !== agent.id || this.ctx.agents.get(agent.id)?.session !== session) {
      throw new RemoteError('sdd-panel/session-unavailable', 'Сессия панели больше не активна.', {});
    }
    return session;
  }
}

function remoteFailure(error, signal) {
  signal.throwIfAborted();
  const details = {};
  let code = typeof error?.code === 'string' ? error.code : 'unavailable';
  if (typeof error?.code === 'number') {
    details.rpcCode = error.code;
    if (Number.isSafeInteger(error.data?.sddCode)) details.sddCode = error.data.sddCode;
    code = new Map([[-32001, 'gate-conflict'], [-32002, 'not-initialized'], [-32003, 'busy'],
      [-32004, 'scope-unavailable'], [-32005, 'scope-conflict'], [-32602, 'invalid-params']])
      .get(error.code) ?? 'operation-failed';
  }
  return new RemoteError(`sdd-panel/${code}`, error?.message ?? 'Не удалось подключиться к SDD.', details);
}
