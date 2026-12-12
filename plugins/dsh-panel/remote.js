import { createTypertRemoteInfo } from '@deepseek-ai/dsh-typert-protocol/remote-info';
import { z } from 'zod';

export const packageId = '@workflow-sdd/dsh-panel';
export const serviceKey = 'workflowSddPanel';

const sessionId = {
  mode: 'strict', typeSymbol: '@deepseek-ai/dsh-session/types#SessionId',
  create: () => z.string().min(1).max(256),
};
const agent = { name: 'agent', wire: 'agentId', source: 'lookup', lookup: 'agent', codec: sessionId, strictCodec: sessionId };
const overview = {
  mode: 'strict', typeSymbol: `${packageId}#Overview`,
  create: () => z.strictObject({
    root: z.string(),
    gitRoot: z.string().nullable(),
    generation: z.uuid(),
    writable: z.boolean(),
    changes: z.json().nullable(),
    features: z.json().nullable(),
    gates: z.json().nullable(),
    runs: z.json().nullable(),
    issues: z.array(z.strictObject({ part: z.string(), code: z.string(), message: z.string() })),
  }),
};
const text = { mode: 'strict', typeSymbol: 'string', create: () => z.string().min(1).max(512) };
const json = { mode: 'strict', typeSymbol: `${packageId}#Detail`, create: () => z.json() };
function detail(...fields) {
  return { ...direct, parameters: [agent, ...fields.map(name => ({ name, wire: name, source: 'json', codec: text, strictCodec: text }))], result: json };
}
const direct = {
  service: serviceKey, invocation: { kind: 'direct' }, parameters: [agent],
  cancellation: { parameter: 'signal' }, result: overview,
};
const inputText = () => z.string().min(1).max(512).refine(value => !value.includes('\0'));
const gateVersion = () => ({
  change: inputText(), step: inputText(), attempt: z.int().positive(), post: z.string().regex(/^[a-f0-9]{40}(?:[a-f0-9]{24})?$/),
});
const startInput = () => z.strictObject({
  change: inputText(), step: inputText().optional(), agent: z.enum(['codex', 'pi', 'omp']),
  model: inputText().optional(), timeout: z.string().min(1).max(64).optional(),
});
const decisionInput = () => z.discriminatedUnion('action', [
  z.strictObject({ ...gateVersion(), action: z.literal('accept'), reason: inputText().optional() }),
  z.strictObject({ ...gateVersion(), action: z.literal('refine'), kind: z.enum(['doc', 'code', 'both']) }),
  z.strictObject({ ...gateVersion(), action: z.literal('rollback') }),
  z.strictObject({ ...gateVersion(), action: z.literal('comment'), file: inputText(), line: z.int().positive(), text: z.string().max(4096) }),
]);
function parameter(name, typeSymbol, create) {
  const codec = { mode: 'strict', typeSymbol, create };
  return { name, wire: name, source: 'json', codec, strictCodec: codec };
}
function write(type, create) {
  return {
    ...direct,
    parameters: [agent, parameter('generation', 'string', () => z.uuid()), parameter('input', `${packageId}#${type}`, create)],
    result: json,
  };
}

export const TYPERT_REMOTE = createTypertRemoteInfo({
  package: packageId,
  methods: {
    [`${serviceKey}/overview`]: direct,
    [`${serviceKey}/watch`]: { ...direct, mode: 'stream' },
    [`${serviceKey}/readChange`]: detail('change'),
    [`${serviceKey}/readGate`]: detail('change', 'step'),
    [`${serviceKey}/readRun`]: detail('id'),
    [`${serviceKey}/run`]: write('RunInput', startInput),
    [`${serviceKey}/decide`]: write('DecisionInput', decisionInput),
  },
}, z);

export const TYPERT = {
  package: packageId, face: 'host', schemas: [],
  get invocations() { return TYPERT_REMOTE.descriptors; },
  model: { services: [], events: [], objects: [] },
};

export default TYPERT_REMOTE;
