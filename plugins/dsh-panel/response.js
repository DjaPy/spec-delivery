// Validate v2 responses before passing them to the browser. Extra
// fields don't change the meaning of the documented schema-1 fields.
const object = value => value !== null && typeof value === 'object' && !Array.isArray(value);
const string = value => typeof value === 'string';
const name = value => string(value) && value.length > 0 && !value.includes('\0');
const stepId = value => string(value) && /^(?:[1-9][0-9]*|review|fixes)$/.test(value);
const integer = value => Number.isSafeInteger(value) && value >= 0;
const positive = value => integer(value) && value > 0;
const hash = value => string(value) && /^[a-f0-9]{40}(?:[a-f0-9]{24})?$/.test(value);
const runId = value => string(value) && /^[a-z2-7]{26}$/.test(value);
const date = value => string(value) && Number.isFinite(Date.parse(value));
const nullable = check => value => value === null || check(value);
const list = (value, check) => Array.isArray(value) && value.every(check);
const unique = values => new Set(values).size === values.length;

const optional = (value, check) => value === undefined || check(value);
const readiness = value => value === null || typeof value === 'boolean';
const section = value => object(value) && string(value.heading) && string(value.kind);
const featureIssue = value => object(value) && string(value.path) && string(value.code) && string(value.message);
const statusEntry = value => object(value) && name(value.name) && optional(value.ready, readiness)
  && optional(value.readyReason, string) && optional(value.readySections, items => list(items, string))
  && optional(value.sections, items => list(items, section));
const acceptedStep = value => object(value) && string(value.step) && integer(value.attempt) && string(value.time);
const report = value => object(value) && integer(value.count) && nullable(acceptedStep)(value.last);
const registryRow = value => object(value) && name(value.change) && string(value.intent)
  && optional(value.groomedReason, string) && optional(value.sourcePath, string)
  && optional(value.dependencies, nullable(items => list(items, string))) && optional(value.report, nullable(report));
const featureEntry = value => object(value) && name(value.name) && string(value.context)
  && string(value.contextPath) && string(value.registryPath) && optional(value.groomed, readiness)
  && optional(value.groomedReason, string) && list(value.rows, registryRow)
  && nullable(items => list(items, featureIssue))(value.issues);

export function validArtifactResponse(method, doc) {
  // Only check fields the panel needs to read or render, not artifact semantics.
  return method === 'status' ? list(doc.changes, statusEntry) : method === 'feature/status' && list(doc.features, featureEntry);
}
const checkResult = value => ['passed', 'failed', 'invalid'].includes(value);
const gateCheck = value => value === 'unchecked' || checkResult(value);
const refinement = value => ['doc', 'code', 'both'].includes(value);
const gateState = value => ['running', 'pending', 'accepted', 'refined', 'rolled-back', 'aborted'].includes(value);
const stepRunState = value => ['running', 'pending', 'complete', 'failed', 'interrupted'].includes(value);
const stepPhase = value => ['start', 'agent', 'fast', 'fix', 'finish', 'full', 'done'].includes(value);
const chainState = value => ['running', 'pending', 'complete', 'blocked', 'interrupted'].includes(value);
const chainPhase = value => ['claim', 'link', 'publish', 'stopped', 'done'].includes(value);

const file = value => object(value) && name(value.path) && name(value.status);
const finding = value => object(value) && name(value.rule) && string(value.file) && integer(value.line) && string(value.message);
const comment = value => object(value) && name(value.file) && positive(value.line) && string(value.text) && nullable(positive)(value.from);
const gateChecks = value => object(value) && gateCheck(value.fast) && gateCheck(value.full);
function gate(item) {
  return object(item) && name(item.change) && stepId(item.step) && string(item.heading) && positive(item.attempt)
    && gateState(item.state) && nullable(refinement)(item.refine) && hash(item.pre) && nullable(string)(item.reason)
    && (item.post === null ? ['running', 'aborted'].includes(item.state) && item.checks === null : hash(item.post) && gateChecks(item.checks))
    && list(item.files, file) && list(item.findings, finding) && list(item.comments, comment);
}

function runHeader(item) {
  return object(item) && runId(item.id) && (item.kind === 'step' ? stepPhase(item.phase) && stepRunState(item.state)
    : item.kind === 'chain' && chainPhase(item.phase) && chainState(item.state));
}

const checkRef = nullable(value => object(value) && hash(value.tree) && checkResult(value.state));
function stepRun(item) {
  return object(item) && runId(item.id) && name(item.change) && nullable(stepId)(item.step)
    && nullable(positive)(item.attempt) && name(item.agent) && nullable(string)(item.model)
    && stepPhase(item.phase) && stepRunState(item.state) && date(item.started)
    && (item.state === 'running' ? item.finished === null : date(item.finished))
    && nullable(hash)(item.pre) && nullable(hash)(item.post) && integer(item.fixes) && nullable(string)(item.tail)
    && typeof item.gatePending === 'boolean' && nullable(string)(item.reason) && object(item.checks)
    && checkRef(item.checks.fast) && checkRef(item.checks.full)
    && (!item.gatePending || (stepId(item.step) && positive(item.attempt) && hash(item.post)))
    && (item.state !== 'pending' || item.gatePending);
}

const link = value => object(value) && name(value.change) && string(value.handoff) && positive(value.attempt)
  && nullable(hash)(value.commit) && (value.decision === null || value.decision === 'accepted');
function chainRun(item) {
  return object(item) && runId(item.id) && string(item.address) && /^[^/\0]+\/[^/\0]+$/.test(item.address)
    && chainPhase(item.phase) && chainState(item.state) && nullable(name)(item.current) && nullable(hash)(item.head)
    && list(item.links, link) && item.links.length > 0 && unique(item.links.map(link => link.change))
    && nullable(string)(item.reason) && integer(item.code);
}

function decisionResult(action, item, request) {
  // An acceptance report changes the checkout, not the saved post of the gate.
  if (!['change', 'step', 'attempt', 'post'].every(key => item[key] === request[key])) return false;
  switch (action) {
    case 'accept': return item.state === 'accepted' && item.reason === (request.reason?.toWellFormed() || null);
    case 'refine': return item.state === 'refined' && item.refine === request.kind;
    case 'rollback': return item.state === 'rolled-back';
    case 'comment': {
      const note = item.comments.at(-1);
      // The server returns the just-appended comment with one-line text.
      const text = request.text.toWellFormed().replace(/[\p{Cc}\p{Cf}]/gu, ' ').replace(/^\p{White_Space}+|\p{White_Space}+$/gu, '');
      return item.state === 'pending' && note?.from === null && note.file === request.file.toWellFormed()
        && note.line === request.line && note.text === text;
    }
    default: return false;
  }
}

function runResult(doc, request) {
  const item = doc.run?.run;
  if (!stepRun(item) || item.change !== request.change || (request.step !== undefined && item.step !== request.step)
      || item.agent !== request.agent || item.model !== (request.model?.toWellFormed() || null) || !integer(doc.sddCode)) return false;
  // Error responses can include the last saved (even in-progress) record.
  if (doc.sddCode === 16) return item.state === 'pending' && item.phase === 'done';
  if (doc.sddCode === 0) return item.state === 'complete' && item.phase === 'done' && item.step === null
    && !item.gatePending && item.checks.full?.state === 'passed';
  return true;
}

export function validExecutionResponse(method, doc, request) {
  switch (method) {
    case 'gate/list': return list(doc.gates, gate) && unique(doc.gates.map(item => `${item.change}\0${item.step}`));
    case 'gate/show': return list(doc.gates, gate) && doc.gates.length === 1
      && doc.gates[0].change === request.change && doc.gates[0].step === request.step;
    case 'run/list': return list(doc.runs, runHeader) && unique(doc.runs.map(item => item.id));
    case 'run/show': return Object.hasOwn(doc, 'run') ? !Object.hasOwn(doc, 'chains') && stepRun(doc.run) && doc.run.id === request.id
      : list(doc.chains, chainRun) && doc.chains.length === 1 && doc.chains[0].id === request.id;
    case 'apply': case 'step/run': return runResult(doc, request);
    case 'gate/accept': case 'gate/refine': case 'gate/rollback': case 'gate/comment':
      return list(doc.gates, gate) && doc.gates.length === 1 && decisionResult(method.slice(5), doc.gates[0], request);
    default: return false;
  }
}
