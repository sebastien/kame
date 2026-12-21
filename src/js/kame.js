#!/usr/bin/env node
// Kame JavaScript CLI: the WebAssembly counterpart of the native CLI in
// docs/spec/009-cli.md. One ESM file, Node 18+, no third-party dependencies,
// an adjacent kame.wasm. See docs/spec/010-wasm.md.
//
// The command grammar (options, defaults, arity, conflicts, usage diagnostics)
// is parsed by the shared portable `cli` package inside the module via
// kame_wasm_cli, so the native CLI and this wrapper accept the same words. This
// file supplies only host capabilities and stream/exit policy.
import { link, lstat, mkdir, mkdtemp, open, readFile, readlink, rename, rm, stat, unlink } from 'node:fs/promises';
import { accessSync, closeSync, constants as fsConstants, createReadStream, createWriteStream, existsSync, fstatSync, ftruncateSync, lstatSync, mkdtempSync, mkdirSync, openSync, readFileSync, readlinkSync, readSync, readdirSync, realpathSync, rmSync, rmdirSync, statSync, unlinkSync, watch as fsWatch, writeFileSync } from 'node:fs';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { dirname, isAbsolute, join, normalize, resolve } from 'node:path';
import { spawn, spawnSync } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import { constants as osConstants, homedir, tmpdir } from 'node:os';
import { Socket } from 'node:net';
import { Writable } from 'node:stream';
import { isatty } from 'node:tty';
import { createRequire } from 'node:module';
import process, { argv, env, stderr, stdout } from 'node:process';

// Numeric graph kinds are part of the stable WASM ABI.
const graphKinds = Object.freeze({ inputs: 0, outputs: 1, span: 2, planRoots: 3, list: 4, listReport: 5 });

// The native cli.BuildSourceCandidates list is authoritative; keep this mirror aligned.
const BUILD_SOURCE_CANDIDATES = ['Kamefile', 'Makefile.km', 'make.km', 'src/km/main.km'];
const BUILD_SOURCE_LIST = BUILD_SOURCE_CANDIDATES.join(', ');
const BUILD_NO_SOURCE_MESSAGE = `no build source found (tried ${BUILD_SOURCE_LIST})`;

// Children run in their own process group so a signal terminates the whole
// tree, and a forced termination reports 128 plus the signal number.
const activeChildren = new Set();
const cleanupChildren = new WeakSet();
const invocationCancellations = new Set();
const invocationDisposals = new Set();
const activeCacheLocks = new Set();
let interruptedStatus = 0;
let watchDisposalActive = false;

function installSignals() {
  for (const signal of ['SIGINT', 'SIGTERM']) {
    process.on(signal, () => {
      if (interruptedStatus) return;
      clearDashboard();
      interruptedStatus = 128 + (osConstants.signals[signal] ?? 0);
      emitTaskbar(0, 0); taskbarEnabled = false;
      syncOutputReaders();
      const reaped = [...activeChildren].map((child) => new Promise((resolve) => child.once('close', resolve)));
      for (const cancellation of invocationCancellations) cancellation.abort();
      const cacheReleases = [...activeCacheLocks].map((release) => release());
      // Watch sessions stop retained services through their graceful
      // cancellation requests during disposal; do not SIGKILL those children
      // from the signal handler before that path runs.
      const treeStops = watchDisposalActive ? [] : [...activeChildren].filter(child => !cleanupChildren.has(child)).map((child) => signalProcessTree(child, 'SIGKILL'));
      Promise.all([...reaped, ...treeStops, ...invocationDisposals, ...cacheReleases]).then(() => process.exit(interruptedStatus));
    });
  }
}

function track(child, group = undefined, finalizing = false) {
  activeChildren.add(child);
  if (finalizing) cleanupChildren.add(child);
  trackProcessGroup(child, group);
  child.once('close', () => {
    activeChildren.delete(child);
  });
}

function trackProcessGroup(child, group) {
  if (!group) return;
  group.children.add(child);
  child.once('close', () => group.children.delete(child));
  // A pipeline can start several children on the same turn.
  queueMicrotask(group.markReady);
}

function signalProcessTree(child, signal = 'SIGKILL') {
  if (!child || child.pid === undefined) return Promise.resolve();
  if (process.platform === 'win32') {
    const killer = spawn('taskkill.exe', ['/PID', `${child.pid}`, '/T', '/F'], { stdio: 'ignore', windowsHide: true });
    return new Promise((resolve) => {
      killer.once('error', () => { try { child.kill(signal); } catch {} resolve(); });
      killer.once('close', resolve);
    });
  }
  try { process.kill(-child.pid, signal); } catch { try { child.kill(signal); } catch {} }
  return Promise.resolve();
}

async function cancelProcessGroup(group, graceMS = 5000) {
  if (!group) return;
  await group.ready;
  for (const stage of group.stages.values()) stage.close({ status: 0, signal: 0, outcome: 2 });
  const children = [...group.children];
  const reaped = children.map((child) => new Promise((resolve) => child.once('close', resolve)));
  let timer;
  try {
    await Promise.all(children.map((child) => signalProcessTree(child, process.platform === 'win32' ? 'SIGKILL' : 'SIGTERM')));
    timer = setTimeout(() => { for (const child of children) if (group.children.has(child)) void signalProcessTree(child, 'SIGKILL'); }, graceMS);
    timer.unref();
    await Promise.all(reaped);
  } finally { clearTimeout(timer); }
}

// A blocked public sink must stop every publishing child pipe. One pair of
// drain listeners serves concurrent children without accumulating listeners.
const publishedReaders = new Set();
const publicationWaiters = new Set();
function syncOutputReaders() {
  const blocked = stdout.writableNeedDrain || stderr.writableNeedDrain;
  if (!blocked || interruptedStatus) for (const settle of publicationWaiters) settle();
  for (const reader of publishedReaders) {
    if (blocked && !interruptedStatus && !reader.stopped()) reader.stream.pause();
    else reader.stream.resume();
  }
}
function waitOutputReady(signal) {
  if ((!stdout.writableNeedDrain && !stderr.writableNeedDrain) || interruptedStatus || signal?.aborted) return Promise.resolve();
  return new Promise((resolveReady) => {
    const settle = () => {
      publicationWaiters.delete(settle);
      signal?.removeEventListener('abort', settle);
      resolveReady();
    };
    publicationWaiters.add(settle);
    signal?.addEventListener('abort', settle, { once: true });
  });
}
stdout.on('drain', syncOutputReaders);
stderr.on('drain', syncOutputReaders);
function publishReader(stream, publish, stopped) {
  const reader = { stream, stopped };
  publishedReaders.add(reader);
  stream.on('data', (chunk) => { publish(chunk); syncOutputReaders(); });
  stream.once('close', () => publishedReaders.delete(reader));
  syncOutputReaders();
}

const STAGE = 2;
const here = dirname(fileURLToPath(import.meta.url));
const wasmPath = env.KAME_WASM ? resolve(env.KAME_WASM) : resolve(here, 'kame.wasm');

function version() {
  if (env.KAME_VERSION) return env.KAME_VERSION;
  for (const candidate of [resolve(here, 'VERSION'), resolve(here, '..', 'VERSION')]) {
    try {
      return readFileSync(candidate, 'utf8').trim();
    } catch {
      // try the next location
    }
  }
  return 'unknown';
}

function versionIdentity() {
  try {
    let metadata;
    for (const candidate of [join(here, 'PROVENANCE.json'), join(here, '..', 'PROVENANCE.json')]) {
      try { lstatSync(candidate); }
      catch (error) { if (error.code === 'ENOENT') continue; return null; }
      if (!statSync(candidate).isFile()) return null;
      metadata = JSON.parse(readFileSync(candidate, 'utf8'));
      break;
    }
    if (metadata?.schema !== 1 || typeof metadata.version !== 'string' ||
        !/^[A-Za-z0-9.+-]+$/.test(metadata.version) || metadata.version === 'latest' ||
        typeof metadata.sourceRevision !== 'string' || !metadata.sourceRevision.trim() || metadata.sourceRevision === 'unknown' ||
        typeof metadata.created !== 'string' || !Number.isFinite(Date.parse(metadata.created)) || !Array.isArray(metadata.subjects)) return null;
    const subjects = new Map();
    for (const subject of metadata.subjects) {
      if (typeof subject?.name !== 'string' || !subject.name || typeof subject.sha256 !== 'string' ||
          !/^[0-9a-f]{64}$/.test(subject.sha256) || subjects.has(subject.name)) return null;
      subjects.set(subject.name, subject.sha256);
    }
    for (const [name, path] of [['kame.js', fileURLToPath(import.meta.url)], ['kame.wasm', wasmPath]]) {
      if (!subjects.has(name) || !statSync(path).isFile() ||
          createHash('sha256').update(readFileSync(path)).digest('hex') !== subjects.get(name)) return null;
    }
    return { version: metadata.version, buildID: metadata.sourceRevision };
  } catch {
    // Local byte correspondence is optional reporting, never authentication.
    return null;
  }
}

let jsonMode = false;
let outputMode = 'ansi';
let outputColor = false;
let presentationCommand = 'build';
let presentationSubject = '';
let invocationHadDiagnostic = false;
let dashboardRows = 0;
let dashboardWidth = 0, dashboardHeight = 0;
let dashboardFrame = '';
let presentationModule = null;
let presentationDryRun = false;
let dashboardUnsafe = false;
let dashboardPending = false;
let dashboardLast = 0;
let formatCounts = { completed: 0, failed: 0, cancelled: 0 };
let watchIdle = false;
const cliLockWaits = new Map();
// A resized terminal may reflow the region we previously painted. Retire its
// coordinates on the resize event before another timer can erase that region.
stderr.on('resize', () => {
  if (!dashboardRows) return;
  dashboardRows = 0;
  dashboardFrame = '';
  dashboardUnsafe = true;
  stderr.write('\n');
});
let watchCycle = 0, watchCycleElapsed = 0;
// lastDiagnostic holds the rich diagnostic from the most recent failed target
// event, so the trailing --json diagnostic matches the native duplicate.
let lastDiagnostic = null;

// Presentation state for the primary invocation's human output. The wrapper
// mirrors the native CLI's progress, stream forwarding, diagnostic rendering,
// and summary so non-JSON runs read the same on both backends.
let diagnosticFormat = 'plain';
let diagnosticColor = false;
let buildProgress = null;
let buildStartedAt = 0;
let primarySource = null;
const sourceTexts = new Map();

function diagnostic(code, message) {
  invocationHadDiagnostic = true;
  clearDashboard();
  const detail = lastDiagnostic ?? { code, severity: 'error', message };
  if (jsonMode) {
    stdout.write(`${JSON.stringify({ schema: 1, type: 'diagnostic', diagnostic: detail })}\n`);
    return;
  }
  stderr.write(renderDiagnostic(detail, primarySource, 80));
}

// resolveColor mirrors the native CLI: color only applies to the human format
// and respects NO_COLOR, CLICOLOR, CLICOLOR_FORCE, TERM, and a TTY check.
function resolveColor(color, format, destination = stderr) {
  if (format !== 'human' || color === 'never') return false;
  if (color === 'always') return true;
  if (env.NO_COLOR || env.CLICOLOR === '0' || env.TERM === 'dumb') return false;
  if (env.CLICOLOR_FORCE && env.CLICOLOR_FORCE !== '0') return true;
  return destination.isTTY === true;
}

const semanticStyles = {
	'worker.tool': '33',
  'target.rule': '33', 'target.service': '36', 'target.task': '35', 'target.artifact': '34',
  heading: '1', 'value.target': '1', 'value.symbol': '1', 'value.tool': '1', 'value.option': '1', 'diagnostic.code': '1',
  'value.path': '36', location: '36', 'message.info': '36', 'status.running': '36', 'progress.complete': '36',
  'message.tip': '1;36', 'message.warning': '93', 'status.retrying': '93', 'status.cancelled': '33',
  'message.error': '1;31', 'message.fatal': '1;31', 'status.failed': '1;31',
  'status.success': '32', 'status.reused': '32', 'status.ready': '32', 'text.muted': '2', structure: '2',
};
function styled(token, text, enabled = diagnosticColor) {
  const code = enabled && semanticStyles[token];
  return code ? `\x1b[${code}m${text}\x1b[0m` : text;
}
function configurePresentation(inv) {
  outputMode = inv.output || 'ansi';
  jsonMode = outputMode === 'json' || inv.json === true;
  diagnosticFormat = inv.diagnosticFormat || (outputMode === 'ansi' ? 'human' : 'plain');
  diagnosticColor = resolveColor(inv.color, 'human');
  outputColor = resolveColor(inv.color, 'human', stdout);
}
function processExitStatus(diagnostic, explicitRun) {
  if (diagnostic?.code === 'OPT_CONFLICT') return 2;
  const cause = diagnostic?.cause;
  if (!explicitRun || diagnostic?.code !== 'RECIPE_FAIL' || cause?.kind !== 'process' || !Number.isSafeInteger(cause.status)) return 1;
  if (Number.isSafeInteger(cause.signal) && cause.signal > 0) return 128 + cause.signal;
  return cause.status || 1;
}
function writeReport(heading, document, verbose = false) {
  const encoded = typeof document === 'string' || Buffer.isBuffer(document) || document instanceof Uint8Array;
  if (jsonMode && encoded) {
    const bytes = Buffer.from(document);
    stdout.write(bytes);
    if (bytes.at(-1) !== 10) stdout.write('\n');
    return;
  }
  const data = encoded ? JSON.parse(Buffer.from(document).toString('utf8')) : document;
  if (jsonMode) { stdout.write(`${JSON.stringify(data)}\n`); return; }
  stdout.write(`${styled('heading', heading, outputColor)}\n`);
  const write = (value, label = '', depth = 1, root = false) => {
    if (value && typeof value === 'object') {
      if (label) { stdout.write(`${'  '.repeat(depth)}${styled('value.symbol', label, outputColor)}\n`); depth++; }
      if (Array.isArray(value)) {
        if (!value.length) stdout.write(`${'  '.repeat(depth)}${depth === 1 ? heading === 'tools' ? 'no referenced tools' : heading === 'cache list' ? 'no managed records' : heading.startsWith('inputs ') ? 'no inputs' : heading.startsWith('outputs ') ? 'no outputs' : 'no entries' : '(none)'}\n`);
        for (const item of value) write(item, '', depth);
      } else for (const [key, item] of Object.entries(value)) { if (!root || (key !== 'schema' && key !== 'type')) write(item, key, depth); }
      return;
    }
    const plain = ['', 'source', 'path', 'target', 'name', 'kind', 'freshness', 'backend', 'key'].includes(label) && value !== '' && !/[\s\x00-\x1f\x7f]/u.test(value);
    let text = value === null ? 'nil' : typeof value === 'string' ? plain ? value : JSON.stringify(value).replaceAll('${', '\\${') : String(value);
    if (label === 'path' && value === '') text = 'unavailable';
    stdout.write(`${'  '.repeat(depth)}${label ? `${styled('value.symbol', label, outputColor)}: ` : ''}${styled(['source', 'path', 'target', ''].includes(label) ? 'value.path' : 'value.literal', text, outputColor)}\n`);
  };
  if (data.type === 'list') writeTargetReport(data);
  else if (data.schema === 2 && data.type) writeInspectionReport(data, write, verbose);
  else write(data, '', 1, true);
}

function writeTargetReport(doc) {
  if (!doc.entries.length) stdout.write('  no entries\n');
  for (const [group, heading, token] of [['rules', 'Rules', 'target.rule'], ['services', 'Services', 'target.service'], ['tasks', 'Tasks', 'target.task'], ['artifacts', 'Artifacts', 'target.artifact']]) {
    let entries = doc.entries.filter((entry) => entry.group === group);
    if (group === 'artifacts') entries = [...entries.filter((entry) => !entry.status), ...entries.filter((entry) => entry.status)];
    if (!entries.length) continue;
    stdout.write(`  ${styled(token, heading, outputColor)}\n`);
    for (const entry of entries) {
      const [label, statusToken] = entry.status === 'built' ? ['ok', 'status.success'] : entry.status === 'outdated' ? ['out of date', 'message.warning'] : [entry.status, entry.status === 'missing' ? 'status.failed' : 'text.muted'];
      stdout.write(`    ${styled(token, shortReportField(entry.name), outputColor)}${label ? `  ${styled(statusToken, label, outputColor)}` : ''}${entry.summary ? `  ${styled('text.muted', shortReportField(entry.summary), outputColor)}` : ''}\n`);
    }
  }
}

function writeInspectionReport(doc, write, verbose) {
  const resources = doc.resources, producers = doc.producers;
  const downstream = doc.direction === 'downstream';
  const producer = (id) => producers.find((p) => p.id === id);
  const text = (value, token = 'value.path') => styled(token, shortReportField(value), outputColor);
  const inlineField = (key, value) => {
    const label = key === 'reusePolicy' ? 'reuse' : key;
    const plain = ['', 'source', 'path', 'target', 'name', 'kind', 'freshness', 'backend', 'key', 'reuse'].includes(label) && typeof value === 'string' && value !== '' && !/[\s\x00-\x1f\x7f]/u.test(value);
    const rendered = value === null ? 'nil' : typeof value === 'string' ? plain ? value : JSON.stringify(value).replaceAll('${', '\\${') : typeof value === 'object' ? JSON.stringify(value) : String(value);
    const token = ['source', 'path', 'target'].includes(label) ? 'value.path' : 'value.literal';
    return `${styled('value.symbol', label, outputColor)}: ${styled(token, rendered, outputColor)}`;
  };
  stdout.write('  scope: declared and read-only resolved\n');
  if (downstream) stdout.write('  direction: downstream · potentially affected, not guaranteed to rebuild\n');
  for (let section = 0; section < 3; section++) {
    const label = section === 1 ? 'configuration' : section === 2 ? 'logical / value / service resources' : doc.type === 'outputs' ? 'artifacts' : doc.type === 'plan' ? 'files' : 'file inputs';
    stdout.write(`  ${styled('heading', label, outputColor)}\n`);
    let count = 0;
    if (doc.depth !== 0) for (const r of resources) {
      const file = r.key.kind === 'file', config = r.roles.includes('configuration');
      const include = section === 1 ? config : section === 2 ? !file && !config : file && !config && (doc.type === 'plan' || r.roles.includes(doc.type === 'outputs' ? 'artifact' : 'input'));
      if (!include) continue;
      count++;
      const references = new Set(doc.dependencies.filter((d) => d.resource === r.id).map((d) => d.producer));
      if (producer(r.producer)) references.add(r.producer);
      stdout.write(`    ${text(r.display)} [${references.size}]${r.status ? ` · ${r.status}` : ''}\n`);
    }
    if (!count) stdout.write(`    ${section === 0 && doc.truncated ? 'not expanded at requested depth' : section === 0 && doc.deferred.length ? 'unresolved discovery; see boundaries below' : section === 0 && doc.type === 'inputs' ? 'no inputs' : section === 0 && doc.type === 'outputs' ? 'no declared artifacts' : '(none)'}\n`);
  }
  if (downstream && producers.length) {
    stdout.write('  affected relationships\n');
    const seen = new Set();
    for (const d of doc.dependencies) {
      if (d.orderOnly) continue;
      const r = resources.find((r) => r.id === d.resource);
      const key = `${d.resource}:${d.producer}`;
      if (seen.has(key) || (!r.root && !r.roles.includes('artifact') && !r.producer)) continue;
      seen.add(key);
      stdout.write(`    ${text(r.display)} → ${text(producer(d.producer).target, 'value.target')}${d.potential ? ' · potential glob member' : ''}\n`);
    }
  }
  if (doc.type === 'plan') {
    stdout.write('  producers\n');
    for (const p of producers) {
      const definition = p.kind === 'definition' && p.text;
      let line = definition ? `    ${text(p.text, 'value.literal')}` : `    ${text(p.target, 'value.target')} · ${text(p.kind, 'value.literal')}`;
      for (const [key, value] of Object.entries(p)) {
        if (['id', 'resource', 'target', 'kind', 'outputs'].includes(key)) continue;
        if (definition) continue;
        if (!verbose && ['span', 'rule', 'text'].includes(key)) continue;
        if (!verbose && ((value !== null && typeof value === 'object' && Object.keys(value).length === 0) || (key === 'freshness' && value === 'unknown'))) continue;
        line += ` · ${inlineField(key, value)}`;
      }
      stdout.write(`${line}\n`);
    }
    stdout.write(`  stages · dependency ordering, not global barriers${doc.truncated || doc.deferred.length ? ' · partial' : ''}\n`);
    for (const stage of doc.stages) {
      stdout.write(`    stage ${stage.number}${stage.producers.length > 1 ? ' · parallel eligible' : ''}${stage.producers.map((id) => ` · ${text(producer(id).target, 'value.target')}`).join('')}\n`);
    }
    for (const d of doc.dependencies.filter((d) => d.group > 1)) stdout.write(`    sequence barrier: ${text(producer(d.producer).target, 'value.target')} · group ${d.group} follows earlier groups\n`);
    if (doc.tools?.length) {
      stdout.write('  tools · first required stage\n');
      for (const { name, path, stage } of doc.tools) {
        stdout.write(`    stage ${stage} · ${text(name, 'worker.tool')}${path ? ` → ${text(path)}` : ''}\n`);
      }
    }
  }
  if (doc.truncated) stdout.write(`  truncated: deeper ${downstream ? 'consumers' : 'producer inputs'} omitted\n`);
  if (doc.deferred.length) {
    stdout.write('  discovery boundaries\n');
    const boundaries = new Map();
    for (const d of doc.deferred) {
      const path = resources.find((r) => r.id === (d.resource || producer(d.producer)?.resource))?.display || 'consumer discovery';
      if (!boundaries.has(path)) boundaries.set(path, new Set());
      boundaries.get(path).add(d.reason);
    }
    for (const [path, attributes] of boundaries) stdout.write(`    ${text(path)} · ${[...attributes].join(' · ')}\n`);
  }
}
function writeDataResult(type, fields, bytes, includeData = true) {
  const record = { schema: 1, type, ...fields };
  if (includeData) {
    const data = Buffer.from(bytes ?? '');
    const text = data.toString('utf8');
    const valid = Buffer.from(text, 'utf8').equals(data);
    record.data = valid ? text : data.toString('base64'); record.encoding = valid ? 'utf-8' : 'base64';
  }
  stdout.write(`${JSON.stringify(record)}\n`);
}
let taskbarEnabled = false, taskbarState = -1, taskbarPercent = 0;
function emitTaskbar(state, percent) {
  if (!taskbarEnabled || (taskbarState === state && taskbarPercent === percent)) return;
  stderr.write(`\x1b]9;4;${state};${percent}\x1b\\`);
  taskbarState = state; taskbarPercent = percent;
}
function updateTaskbar() {
  if (!taskbarEnabled) return;
  if (watchIdle) { emitTaskbar(0, 0); return; }
  const estimate = JSON.parse(presentationModule.present({ op: 'estimate' }));
  const percent = Math.max(taskbarPercent, estimate.known ? estimate.percent : 0);
  emitTaskbar(buildProgress?.failed ? 2 : estimate.known ? 1 : 3, percent);
}
function finishTaskbar(status) {
  if (taskbarState === 0) return;
  const cancelled = status >= 128 || (buildProgress?.cancelled && !buildProgress?.failed);
  emitTaskbar(status === 0 ? 1 : cancelled ? 4 : 2, status === 0 ? 100 : taskbarPercent);
  emitTaskbar(0, 0);
}
function liveDashboard() {
  return !jsonMode && outputMode === 'ansi' && stderr.isTTY === true && env.TERM !== 'dumb' && stderr.columns >= 40 && stderr.rows >= 4 && !dashboardUnsafe && !dashboardPending;
}
function clearDashboard() {
  if (dashboardRows && (stderr.columns !== dashboardWidth || stderr.rows !== dashboardHeight)) {
    // Reflow makes the old region's coordinates unsafe to erase.
    dashboardRows = 0; dashboardUnsafe = true; stderr.write('\n'); return;
  }
  if (dashboardRows) stderr.write('\x1b[1A\r\x1b[2K'.repeat(dashboardRows));
  dashboardRows = 0;
  dashboardFrame = '';
}
function rawPublication(destination, bytes) {
  if (destination.isTTY) {
    clearDashboard();
    const data = Buffer.from(bytes);
    if (data.includes(27) || data.includes(13)) dashboardUnsafe = true;
    if (data.length) dashboardPending = data.at(-1) !== 10;
  }
  destination.write(bytes);
}
function shortField(text, width) {
  if (/[\x00-\x1f\x7f]/u.test(text)) return '(see log)';
  const segments = [...new Intl.Segmenter(undefined, { granularity: 'grapheme' }).segment(text)].map(({ segment }) => ({
    segment, size: /[\ufe0f\u{1f1e6}-\u{1f1ff}]/u.test(segment) ? 2 : Math.max(...[...segment].map((rune) => displayWidth(rune.codePointAt(0)))),
  }));
  if (segments.reduce((total, item) => total + item.size, 0) <= width) return text;
  let result = '', cells = 0;
  for (const { segment, size } of segments) {
    if (cells + size > width - 1) break;
    result += segment; cells += size;
  }
  return `${result}…`;
}
function redrawDashboard() {
  updateTaskbar();
  if (dashboardRows && (stderr.columns !== dashboardWidth || stderr.rows !== dashboardHeight)) { clearDashboard(); return; }
  if (!liveDashboard()) { clearDashboard(); return; }
  if ((!buildProgress && !cliLockWaits.size) || stdout.writableNeedDrain || stderr.writableNeedDrain) return;
  if (watchIdle && dashboardRows && !cliLockWaits.size) return;
  const now = performance.now();
  if (now - dashboardLast < 100) return;
  dashboardLast = now;
  const erase = '\x1b[1A\r\x1b[2K'.repeat(dashboardRows);
  const width = stderr.columns, height = stderr.rows;
  dashboardWidth = width; dashboardHeight = height;
  if (cliLockWaits.size) {
    const event = cliLockWaits.values().next().value;
    const lines = [
      `  ${styled('message.warning', '! BLOCKED')}  ${shortField(`${event.kind} lock · ${lockDuration(event.elapsedMs)}`, width - 15)}`,
      lockField('lock:', event.path, 'value.path', width),
      lockField('owner:', lockOwnerText(event.owner), 'value.tool', width),
    ];
    stderr.write(`${erase}${lines.join('\n')}\n`);
    dashboardRows = lines.length;
    dashboardFrame = `${lines.join('\n')}\n`;
    return;
  }
  const frame = presentationModule.present({ op: 'frame', command: presentationCommand, subject: presentationSubject,
    dryRun: presentationDryRun, idle: watchIdle, cycle: watchCycle, width, height, color: diagnosticColor,
    elapsedMS: watchIdle ? watchCycleElapsed : Math.max(0, Math.floor(now - buildStartedAt)), tracked: true,
  });
  const lines = frame.trimEnd().split('\n');
  const update = presentationModule.present({ op: 'paint', frame, previous: dashboardFrame, previousRows: dashboardRows, rows: lines.length });
  if (update) stderr.write(`\x1b[?2026h${update}\x1b[?2026l`);
  dashboardRows = lines.length; dashboardFrame = frame;
}
function observeCLIEvent(event, scope) {
  if (!['target-started', 'target-estimate', 'target-completed', 'target-failed', 'target-cancelled', 'process-started', 'process-exited', 'service-state', 'work-started', 'work-finished'].includes(event.type)) return;
  presentationModule.observePresentation(presentationEvent(event), scope);
  buildProgress = JSON.parse(presentationModule.present({ op: 'counts' }));
}
function presentationEvent(event) {
  // Do not copy diagnostics, argv, or stream payloads into lifecycle state.
  return { type: event.type, node: event.node, generation: event.generation, attempt: event.attempt,
    estimateMS: event.estimateMS,
    request: event.request, target: event.target, program: event.program, state: event.state,
    resource: event.resource ? { kind: event.resource.kind, name: event.resource.name } : undefined };
}
function resetProgress() {
  taskbarState = -1; taskbarPercent = 0;
  emitTaskbar(3, 0);
  presentationModule.observePresentation({ type: 'cycle' });
  buildProgress = JSON.parse(presentationModule.present({ op: 'counts' }));
}

function lockOwnerText(owner) {
  if (!owner) return 'unavailable';
  return `PID ${owner.pid}${owner.command ? ` — ${owner.command}` : ''} (recorded)`;
}

function lockDuration(milliseconds) { return `${(Math.max(0, milliseconds) / 1000).toFixed(1)}s`; }

function lockField(label, value, token, width = 0) {
  const clean = value.replace(/[\x00-\x1f\x7f]/gu, '?');
  return `  ${styled(label === 'Ctrl-C' ? 'message.tip' : 'text.muted', label.padEnd(8))}${styled(token, width ? shortField(clean, width - 12) : clean)}`;
}

function reportCacheLock(lock, state, owner, elapsedMs, context, notice) {
  const event = { schema: 1, type: `lock-${state}`, kind: 'cache', path: lock, elapsedMs, owner: owner ? {
    pid: owner.pid, command: typeof owner.command === 'string' ? owner.command.slice(0, 128).replace(/[\x00-\x1f\x7f]/gu, '?') : '', verified: false,
    ...(Number.isFinite(owner.acquiredAt) && owner.acquiredAt <= Date.now() ? { heldMs: Math.max(0, Date.now() - owner.acquiredAt) } : {}),
  } : null };
  if (context.api === true) { if (notice) context.events?.push(event); return; }
  if (state === 'waiting') cliLockWaits.set(lock, event); else cliLockWaits.delete(lock);
  if (notice) {
    if (context.json) stdout.write(`${JSON.stringify(event)}\n`);
    else if (context.human) {
      clearDashboard();
      if (state === 'acquired') stderr.write(`${styled('status.success', `  ✓ lock acquired after ${lockDuration(elapsedMs)}; continuing`)}\n`);
      else {
        const time = `waiting ${lockDuration(elapsedMs)}${event.owner?.heldMs === undefined ? '' : ` · held ${lockDuration(event.owner.heldMs)}`}`;
        stderr.write(`\n  ${styled('message.warning', '! BLOCKED')}  waiting for exclusive cache lock\n${[
          lockField('lock:', lock, 'value.path'),
          lockField('owner:', lockOwnerText(event.owner), 'value.tool'),
          lockField('time:', time, 'text.muted'),
          lockField('Ctrl-C', 'cancel this invocation; leave the lock in place', 'text.muted'),
        ].join('\n')}\n\n`);
      }
    }
  }
  redrawDashboard();
}

// cacheEntryPath stores one opaque host cache record under the project cache
// root, keyed by the runtime's opaque byte key.
function cacheEntryPath(key) {
  return join(process.cwd(), '.kame', 'cache', 'host', Buffer.from(key).toString('hex'));
}

function cacheLockPath(key) {
  return join(process.cwd(), '.kame', 'cache', 'locks', `host-${Buffer.from(key).toString('hex')}.lock`);
}

function lockOwnerAlive(owner) {
  if (!Number.isSafeInteger(owner?.pid) || owner.pid <= 0) return false;
  try {
    process.kill(owner.pid, 0);
    const start = lockProcessStart(owner.pid);
    return !owner.start || !start || owner.start === start;
  }
  catch (error) { return error.code === 'EPERM'; }
}

function lockProcessStart(pid) {
  if (process.platform !== 'linux') return undefined;
  try {
    const stat = readFileSync(`/proc/${pid}/stat`, 'utf8');
    return stat.slice(stat.lastIndexOf(')') + 2).trim().split(/\s+/u)[19];
  } catch { return undefined; }
}

async function waitForCacheLock(signal) {
  if (signal?.aborted) throw Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' });
  await new Promise((resolveWait, rejectWait) => {
    let timer;
    const finish = (error) => {
      clearTimeout(timer);
      signal?.removeEventListener('abort', cancelled);
      if (error) rejectWait(error); else resolveWait();
    };
    const cancelled = () => finish(Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' }));
    timer = setTimeout(() => finish(), 20);
    signal?.addEventListener('abort', cancelled, { once: true });
  });
}

async function acquireCacheLock(key, context) {
  const signal = context.signal;
  const lock = cacheLockPath(key);
  await mkdir(dirname(lock), { recursive: true });
  const ownerFile = join(lock, 'owner.json');
  const token = randomBytes(16).toString('hex');
  const started = performance.now();
  let waiting = false, lastNotice = -5000;
  try {
    for (;;) {
      if (signal?.aborted) throw Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' });
      try {
        mkdirSync(lock);
        try {
          const owner = { pid: process.pid, token, start: lockProcessStart(process.pid), acquiredAt: Date.now(), command: context.api === true ? 'node (Kame API)' : `kame ${presentationCommand}${presentationSubject ? ` ${presentationSubject}` : ''}` };
          writeFileSync(ownerFile, JSON.stringify(owner), { flag: 'wx', mode: 0o600 });
          if (waiting) reportCacheLock(lock, 'acquired', owner, Math.floor(performance.now() - started), context, true);
        } catch (error) {
          rmSync(lock, { recursive: true, force: true });
          throw error;
        }
        let released = false;
        const release = async () => {
          if (released) return;
          released = true;
          try {
            const owner = JSON.parse(await readFile(ownerFile, 'utf8'));
            if (owner.pid === process.pid && owner.token === token) await rm(lock, { recursive: true, force: true });
          } catch (error) {
            if (error.code !== 'ENOENT' && !(error instanceof SyntaxError)) throw error;
          } finally {
            activeCacheLocks.delete(release);
          }
        };
        activeCacheLocks.add(release);
        return release;
      } catch (error) {
        if (error.code !== 'EEXIST') throw error;
        let stale = false;
        let owner;
        try {
          owner = JSON.parse(await readFile(ownerFile, 'utf8'));
          stale = !lockOwnerAlive(owner);
        } catch (ownerError) {
          if (ownerError.code === 'ENOENT' || ownerError instanceof SyntaxError) {
            try { stale = Date.now() - statSync(lock).mtimeMs > 2000; } catch (statError) { if (statError.code === 'ENOENT') stale = true; else throw statError; }
          } else if (ownerError.code === 'ENOENT') stale = true;
          else throw ownerError;
        }
        if (stale) {
          await rm(lock, { recursive: true, force: true });
          continue;
        }
        waiting = true;
        const elapsedMs = Math.floor(performance.now() - started);
        const notice = elapsedMs - lastNotice >= 5000;
        if (notice) lastNotice = elapsedMs;
        reportCacheLock(lock, 'waiting', lockOwnerAlive(owner) ? owner : null, elapsedMs, context, notice);
        await waitForCacheLock(signal);
      }
    }
  } finally { if (context.api !== true) cliLockWaits.delete(lock); }
}

const cacheRecordsPerBackend = 1024;
function pruneCacheDirectory(directory) {
  let names;
  try { names = readdirSync(directory).sort(); }
  catch (error) { if (error.code === 'ENOENT') return; throw error; }
  const records = [];
  for (const name of names) {
    if (name.startsWith('.kame-write-')) continue;
    try {
      const info = lstatSync(join(directory, name), { bigint: true });
      if (!info.isFile()) continue;
      records.push({ name, time: info.mtimeNs });
    } catch (error) {
      if (error.code !== 'ENOENT') throw error;
    }
  }
  records.sort((a, b) => a.time < b.time ? -1 : a.time > b.time ? 1 : a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
  const remove = records.length - cacheRecordsPerBackend;
  for (let i = 0; i < remove; i++) {
    try { unlinkSync(join(directory, records[i].name)); }
    catch (error) { if (error.code !== 'ENOENT') throw error; }
  }
}

function displayWidth(code) {  if ((code >= 0x0300 && code <= 0x036f) || (code >= 0x1ab0 && code <= 0x1aff) || (code >= 0x1dc0 && code <= 0x1dff) || (code >= 0x20d0 && code <= 0x20ff) || (code >= 0xfe00 && code <= 0xfe0f) || (code >= 0xfe20 && code <= 0xfe2f)) return 0;
  if (code >= 0x1100 && (code <= 0x115f || code === 0x2329 || code === 0x232a || (code >= 0x2e80 && code <= 0xa4cf) || (code >= 0xac00 && code <= 0xd7a3) || (code >= 0xf900 && code <= 0xfaff) || (code >= 0xfe10 && code <= 0xfe19) || (code >= 0xfe30 && code <= 0xfe6f) || (code >= 0xff00 && code <= 0xff60) || (code >= 0xffe0 && code <= 0xffe6) || (code >= 0x20000 && code <= 0x3fffd))) return 2;
  return 1;
}

function runeAt(text, at) {
  const code = text.codePointAt(at);
  return { code, size: code > 0xffff ? 2 : 1 };
}

// Portable source spans count UTF-8 bytes, not JavaScript UTF-16 code units.
function sourceIndex(text, byteOffset) {
  const bytes = Buffer.from(text, 'utf8');
  const offset = Math.max(0, Math.min(byteOffset, bytes.length));
  return bytes.subarray(0, offset).toString('utf8').length;
}

function sourcePosition(text, offset) {
  if (offset < 0) offset = 0;
  if (offset > text.length) offset = text.length;
  let line = 1;
  let column = 1;
  let i = 0;
  while (i < offset) {
    const b = text[i];
    if (b === '\n') { line++; column = 1; i++; continue; }
    if (b === '\r' && i + 1 < text.length && text[i + 1] === '\n') { i++; continue; }
    if (b === '\t') { column += 8 - (column - 1) % 8; i++; continue; }
    const rune = runeAt(text, i);
    if (i + rune.size > offset) break;
    column += displayWidth(rune.code);
    i += rune.size;
  }
  return { line, column };
}

function lineBounds(text, offset) {
  if (offset < 0) offset = 0;
  if (offset > text.length) offset = text.length;
  let start = offset;
  while (start > 0 && text[start - 1] !== '\n') start--;
  let end = offset;
  while (end < text.length && text[end] !== '\n' && text[end] !== '\r') end++;
  return [start, end];
}

function excerptSegmentEnd(text, start, limit, width) {
  let column = 1;
  let i = start;
  while (i < limit) {
    let cells = 1;
    let size = 1;
    if (text[i] === '\t') {
      cells = 8 - (column - 1) % 8;
    } else {
      const rune = runeAt(text, i);
      cells = displayWidth(rune.code);
      size = rune.size;
    }
    if (i !== start && column - 1 + cells > width) break;
    column += cells;
    i += size;
  }
  return i;
}

function marker(text, lineStart, start, end, lineEnd) {
  let out = '';
  let column = 1;
  for (let i = lineStart; i < start;) {
    if (text[i] === '\t') { const cells = 8 - (column - 1) % 8; out += ' '.repeat(cells); column += cells; i++; continue; }
    const rune = runeAt(text, i);
    out += ' '.repeat(displayWidth(rune.code));
    column += displayWidth(rune.code);
    i += rune.size;
  }
  if (end < start) end = start;
  if (end > lineEnd) end = lineEnd;
  let width = 0;
  for (let i = start; i < end;) {
    if (text[i] === '\t') { const cells = 8 - (column - 1) % 8; width += cells; column += cells; i++; continue; }
    const rune = runeAt(text, i);
    width += displayWidth(rune.code);
    column += displayWidth(rune.code);
    i += rune.size;
  }
  if (width < 1) width = 1;
  return `${out}^${'~'.repeat(width - 1)}\n`;
}

function excerptText(text) {
  let column = 1;
  let out = '';
  for (const char of text) {
    const cells = char === '\t' ? 8 - (column - 1) % 8 : displayWidth(char.codePointAt(0));
    out += char === '\t' ? ' '.repeat(cells) : char;
    column += cells;
  }
  return out;
}

function diagnosticExcerpt(text, lineStart, lineEnd, start, end, width, line, token) {
  const rich = diagnosticFormat === 'human';
  const style = rich && diagnosticColor;
  const number = line ? String(line) : '';
  const rail = rich ? ' │ ' : ' | ';
  const ellipsis = rich ? '…' : '...';
  const ellipsisWidth = rich ? 1 : 3;
  const gutter = line ? ` ${number}${rail}` : `    ${rail}`;
  width = Math.max(8, width - number.length - 4 - (line ? 0 : 3));
  let windowStart = lineStart;
  let windowEnd = excerptSegmentEnd(text, windowStart, lineEnd, width);
  const focusLimit = excerptSegmentEnd(text, lineStart, lineEnd, width - ellipsisWidth);
  if ((start >= focusLimit || end > focusLimit) && windowEnd < lineEnd) {
    const column = sourcePosition(text.slice(lineStart, start), start - lineStart).column - 1;
    const context = Math.max(0, Math.min(Math.floor(width / 3), width - 2 * ellipsisWidth - 2));
    if (column > context) windowStart = excerptSegmentEnd(text, lineStart, start, column - context);
  }
  const left = windowStart > lineStart;
  if (left) width -= ellipsisWidth;
  windowEnd = excerptSegmentEnd(text, windowStart, lineEnd, width);
  const right = windowEnd < lineEnd;
  if (right) windowEnd = excerptSegmentEnd(text, windowStart, lineEnd, width - ellipsisWidth);
  let out = styled('structure', gutter, style) + (left ? styled('text.muted', ellipsis, style) : '')
    + excerptText(text.slice(windowStart, windowEnd)) + (right ? styled('text.muted', ellipsis, style) : '') + '\n';
  if (line) {
    const mark = marker(text, windowStart, start, end, windowEnd).trimEnd();
    const indent = mark.search(/\S/u);
    const range = !rich ? mark.slice(indent) : mark.length - indent === 1 ? '╵' : `╰${'─'.repeat(mark.length - indent - 2)}╯`;
    out += ' '.repeat(number.length + 1) + styled('structure', rail, style) + (left ? ' '.repeat(ellipsisWidth) : '')
      + mark.slice(0, indent) + styled(token, range, style) + '\n';
  }
  return out;
}

function severityName(severity) {
  if (severity === 'warning') return 'warning';
  if (severity === 'fatal') return 'fatal';
  return 'error';
}

// renderDiagnostic reproduces the native plain/human diagnostic rendering from
// the event's structured diagnostic and the primary source text.
function renderDiagnostic(d, source, width) {
  if (width < 20) width = 80;
  let out = '';
  const style = diagnosticColor && diagnosticFormat === 'human';
  const label = styled(`message.${severityName(d.severity)}`, severityName(d.severity), style);
  const code = styled('diagnostic.code', d.code, style);
  out += `${label}[${code}]: ${d.target ? `[${d.target}] ` : ''}${d.message}\n`;
  if (d.target) {
    if (d.targetStack && d.targetStack.length > 1) {
      out += `  required by ${d.targetStack.join(' -> ')}\n`;
    }
  }
  out += diagnosticSourceBlock(d.source, d.span, source, width, `message.${severityName(d.severity)}`);
  if (d.frames?.length) out += `\n${styled('heading', 'Trace (innermost first)', style)}\n`;
  for (const [i, frame] of (d.frames ?? []).entries()) {
    const rich = diagnosticFormat === 'human';
    const branch = rich ? i === d.frames.length - 1 ? '  ╰─ ' : '  ├─ ' : '  ';
    const labelToken = frame.kind === 'definition' ? 'target.task' : frame.kind === 'include' ? 'value.path' : 'worker.tool';
    out += styled('structure', branch, style) + styled('text.muted', `#${i}  `, style)
      + (frame.kind ? styled('text.muted', `${frame.kind} `, style) : '') + styled(labelToken, frame.label, style);
    const frameSource = frame.source && diagnosticSource(frame.source, source);
    let start, lineStart, lineEnd;
    if (frame.source) {
      let location = frame.source;
      if (frameSource?.name === frame.source) {
        start = sourceIndex(frameSource.text, frame.span?.start ?? 0);
        const pos = sourcePosition(frameSource.text, start);
        location += `:${pos.line}:${pos.column}`;
        [lineStart, lineEnd] = lineBounds(frameSource.text, start);
      }
      out += styled('structure', rich ? ' · ' : ' at ', style) + styled('location', location, style);
    }
    out += '\n';
    if (frameSource && frameSource.name === frame.source && ![d, ...d.frames.slice(0, i)].some((earlier) => earlier.source === frame.source && lineBounds(frameSource.text, sourceIndex(frameSource.text, earlier.span?.start ?? 0))[0] === lineStart)) {
      out += diagnosticExcerpt(frameSource.text, lineStart, lineEnd, start, sourceIndex(frameSource.text, frame.span?.end ?? 0), width, 0, '');
    }
  }
  for (const note of d.notes ?? []) out += `note: ${note}\n`;
  for (const related of d.related ?? []) {
    out += `note: ${related.message}\n`;
    out += diagnosticSourceBlock(related.source, related.span, source, width, 'location');
  }
  for (const tip of d.tips ?? []) out += `${styled('message.tip', 'help: ', style)}${tip}\n`;
  if (d.cause && d.cause.kind) {
    out += `caused by: ${d.cause.message || (d.cause.kind === 'process' ? 'process exited' : d.cause.kind)}`;
    if (d.cause.status !== undefined) out += ` (status ${d.cause.status})`;
    if (d.cause.signal !== undefined) out += ` (signal ${d.cause.signal})`;
    out += '\n';
  }
  return out;
}

function diagnosticSourceBlock(name, span, primary, width, token) {
  if (!name) return '';
  const style = diagnosticFormat === 'human' && diagnosticColor;
  const arrow = styled('structure', diagnosticFormat === 'human' ? '  ╭─ ' : '  --> ', style);
  const source = diagnosticSource(name, primary);
  if (!source || source.name !== name) return arrow + styled('location', name, style) + '\n';
  const start = sourceIndex(source.text, span?.start ?? 0);
  const end = sourceIndex(source.text, span?.end ?? 0);
  const pos = sourcePosition(source.text, start);
  const [lineStart, lineEnd] = lineBounds(source.text, start);
  return arrow + styled('location', `${name}:${pos.line}:${pos.column}`, style) + '\n' + diagnosticExcerpt(source.text, lineStart, lineEnd, start, end, width, pos.line, token);
}

// diagnosticSource uses the primary source when the names match, otherwise
// reads the referenced file for rendering only.
function diagnosticSource(name, primary) {
  if (sourceTexts.has(name)) return { name, text: sourceTexts.get(name) };
  if (!name || (primary && primary.name === name)) return primary;
  try {
    return { name, text: readFileSync(name, 'utf8') };
  } catch {
    return null;
  }
}

function humanEvent(bytes, scope) {
  const event = JSON.parse(new TextDecoder().decode(bytes));
  if (event.type === 'target-completed' && event.resource?.kind === 'definition') return;
  if (event.type === 'stdout') { rawPublication(stdout, eventData(event)); return; }
  if (event.type === 'stderr') { rawPublication(stderr, eventData(event)); return; }
  if (outputMode === 'ansi' && ['target-reason', 'process-started', 'process-exited', 'target-started', 'service-state'].includes(event.type)) return;
  if (!['target-reason', 'process-started', 'process-exited', 'target-started', 'target-completed', 'target-failed', 'target-cancelled', 'service-state', 'cache-warning', 'input-warning'].includes(event.type)) return;
  clearDashboard();
  if (event.type === 'target-reason') {
    stderr.write(`${styled('message.info', 'info ')}[${event.target}] ${event.decision}: ${event.message}${event.dependency?.resource?.name ? `: ${event.dependency.resource.name}` : ''}\n`);
    return;
  }
  if (event.type === 'process-started') {
    if (liveDashboard()) return;
    if (event.program) {
      const argv = Array.isArray(event.argv) ? event.argv : [];
      stderr.write(`${styled('status.running', 'process')} [${event.target}] process ${event.program}${argv.length ? ` ${argv.join(' ')}` : ''}${event.displayTruncated ? ' …' : ''}\n`);
    }
    return;
  }
  if (event.type === 'process-exited') {
    if (event.runtimeMS !== undefined) stderr.write(`process [${event.target}] finished in ${event.runtimeMS}ms\n`);
    return;
  }
  if (event.type === 'target-started') {
    if (liveDashboard()) return;
    stderr.write(`started [${event.target}]\n`);
    return;
  }
  if (event.type === 'target-completed') {
    writeTargetOutcome(event, 'complete', scope);
    return;
  }
  if (event.type === 'target-failed') {
    writeTargetOutcome(event, 'failed', scope);
    if (event.diagnostic) lastDiagnostic = event.diagnostic;
    return;
  }
  if (event.type === 'target-cancelled') {
    writeTargetOutcome(event, 'cancelled', scope);
    if (event.diagnostic) lastDiagnostic = event.diagnostic;
    return;
  }
  if (event.type === 'service-state') {
    stderr.write(`info [${event.target}] service ${event.state} (generation ${event.generation}, attempt ${event.attempt})\n`);
    return;
  }
  if (['cache-warning', 'input-warning'].includes(event.type) && event.diagnostic) {
    stderr.write(renderDiagnostic(event.diagnostic, primarySource, 80));
  }
}

function eventData(event) {
  if (event.data === undefined) return '';
  if (event.encoding === 'base64') return Buffer.from(event.data, 'base64');
  return event.data;
}

function writeTargetOutcome(event, outcome, scope) {
  stderr.write(presentationModule.present({ op: 'outcome', target: event.target, outcome, ansi: outputMode === 'ansi',
    color: diagnosticColor, width: stderr.isTTY ? Math.max(0, (stderr.columns || 80) - 2) : 0,
    tracked: true, event: presentationEvent(event), scope: String(BigInt.asIntN(64, scope)),
  }));
}

function printSummary(counts = buildProgress, status = 0, elapsedMS = performance.now() - buildStartedAt, command = presentationCommand) {
  clearDashboard();
  stderr.write(presentationModule.present({ op: 'summary', command, status, counts, ansi: outputMode === 'ansi',
    hadDiagnostic: invocationHadDiagnostic, elapsedMS: Math.max(0, Math.floor(elapsedMS)), color: diagnosticColor,
    width: stderr.isTTY ? Math.max(0, (stderr.columns || 80) - 2) : 0,
  }));
}

function diagnosticError(text, fallbackCode) {
  if (typeof text === 'string' && text.length !== 0) {
    const at = text.indexOf(': ');
    if (at > 0) return Object.assign(new Error(text.slice(at + 2)), { code: text.slice(0, at) });
    return Object.assign(new Error(text), { code: fallbackCode });
  }
  return Object.assign(new Error(fallbackCode), { code: fallbackCode });
}

function encodeJSON(value) {
  if (Array.isArray(value)) return `[${value.map(encodeJSON).join(',')}]`;
  if (value !== null && typeof value === 'object') {
    const keys = Object.keys(value).sort();
    return `{${keys.map((key) => `${JSON.stringify(key)}:${encodeJSON(value[key])}`).join(',')}}`;
  }
  return JSON.stringify(value);
}

function isPathTarget(target) {
  return target.startsWith('/') || target.startsWith('./') || target.includes('/');
}

// Glob matching mirrors program.wildcard: a recursive walk from the pattern's
// first wildcard root, segment matching with **, and "./"-prefixed relative
// results.
function matchSegment(pattern, name) {
  let pi = 0;
  let ni = 0;
  let star = -1;
  let mark = 0;
  while (ni < name.length) {
    if (pattern[pi] === '\\' && pi + 1 < pattern.length) {
      if (pattern[pi + 1] === name[ni]) { pi += 2; ni++; continue; }
      if (star >= 0) { pi = star + 1; ni = ++mark; continue; }
      return false;
    }
    if (pi < pattern.length && pattern[pi] === '*') {
      star = pi++;
      mark = ni;
      continue;
    }
    if (pattern[pi] === '?') {
      pi++;
      ni += name.codePointAt(ni) > 0xffff ? 2 : 1;
      continue;
    }
    if (pi < pattern.length && pattern[pi] !== '[' && pattern[pi] === name[ni]) {
      pi++;
      ni++;
      continue;
    }
    if (pi < pattern.length && pattern[pi] === '[') {
      const point = name.codePointAt(ni);
      const result = matchClass(pattern, pi, point);
      if (result.ok) {
        pi = result.next;
        ni += point > 0xffff ? 2 : 1;
        continue;
      }
      if (star >= 0) {
        pi = star + 1;
        ni = ++mark;
        continue;
      }
      return false;
    }
    if (star >= 0) {
      pi = star + 1;
      ni = ++mark;
      continue;
    }
    return false;
  }
  while (pi < pattern.length && pattern[pi] === '*') pi++;
  return pi === pattern.length;
}

function matchClass(pattern, pi, ch) {
  let i = pi + 1;
  const negate = pattern[i] === '^';
  if (negate) i++;
  let matched = false;
  let hasRange = false;
  const readRune = () => {
    if (i === pattern.length || pattern[i] === ']' || pattern[i] === '-') return undefined;
    if (pattern[i] === '\\') i++;
    const value = pattern.codePointAt(i);
    i += value > 0xffff ? 2 : 1;
    return value;
  };
  while (i < pattern.length && pattern[i] !== ']') {
    hasRange = true;
    const start = readRune();
    if (start === undefined) return { ok: false, next: pi + 1 };
    if (pattern[i] === '-') {
      i++;
      const end = readRune();
      if (end === undefined) return { ok: false, next: pi + 1 };
      if (ch >= start && ch <= end) matched = true;
    } else {
      if (start === ch) matched = true;
    }
  }
  if (!hasRange || pattern[i] !== ']') return { ok: false, next: pi + 1 };
  return { ok: matched !== negate, next: i + 1 };
}

function nextSegment(value, end) {
  return end < value.length ? end + 1 : end;
}

function matchSegments(pattern, pi, name, ni) {
  if (pi === pattern.length) return ni === name.length;
  let pend = pi;
  while (pend < pattern.length && pattern[pend] !== '/') pend++;
  let nend = ni;
  while (nend < name.length && name[nend] !== '/') nend++;
  const segment = pattern.slice(pi, pend);
  if (segment === '**') {
    if (pend === pattern.length) return true;
    if (matchSegments(pattern, nextSegment(pattern, pend), name, ni)) return true;
    for (let cursor = ni; cursor < name.length; cursor++) {
      if (name[cursor] === '/' && matchSegments(pattern, nextSegment(pattern, pend), name, cursor + 1)) return true;
    }
    return false;
  }
  if (ni === name.length) return false;
  if (!matchSegment(segment, name.slice(ni, nend))) return false;
  if (pend === pattern.length || nend === name.length) return pend === pattern.length && nend === name.length;
  return matchSegments(pattern, pend + 1, name, nend + 1);
}

function globRoot(pattern) {
  let cut = -1;
  for (let i = 0; i < pattern.length; i++) {
    if (pattern[i] === '*' || pattern[i] === '?' || pattern[i] === '[' || pattern[i] === '\\') { cut = i; break; }
  }
  if (cut < 0) return pattern;
  while (cut > 0 && pattern[cut - 1] !== '/') cut--;
  if (cut === 0) return '.';
  if (cut === 1) return '/';
  return pattern.slice(0, cut - 1);
}

function globExplicitDot(segment) {
  return segment.startsWith('.') || segment.startsWith('\\.');
}

function globEntries(directory) {
  try {
    return readdirSync(directory, { withFileTypes: true });
  } catch (error) {
    if (error.code !== 'ENOENT' && error.code !== 'ENOTDIR') throw error;
    return [];
  }
}

function collectPaths(directory, names, command = false) {
  for (const entry of globEntries(directory)) {
    if (command && entry.name.startsWith('.')) continue;
    const name = join(directory, entry.name);
    names.push(name);
    if (entry.isDirectory()) collectPaths(name, names, command);
  }
}

function collectCommandGlob(directory, parts, pos, names) {
  const segment = parts[pos];
  const final = pos === parts.length - 1;
  if (segment === '**' && final) {
    collectPaths(directory, names, true);
  } else if (segment === '**') {
    collectCommandGlob(directory, parts, pos + 1, names);
    for (const entry of globEntries(directory)) {
      if (entry.isDirectory() && !entry.name.startsWith('.')) collectCommandGlob(join(directory, entry.name), parts, pos, names);
    }
  } else if (!/[*?\[\\]/.test(segment)) {
    const name = join(directory, segment);
    try {
      if (final) {
        lstatSync(name);
        names.push(name);
      } else if (statSync(name).isDirectory()) {
        collectCommandGlob(name, parts, pos + 1, names);
      }
    } catch (error) {
      if (error.code !== 'ENOENT' && error.code !== 'ENOTDIR') throw error;
    }
  } else {
    const dot = globExplicitDot(segment);
    for (const entry of globEntries(directory)) {
      if ((!dot && entry.name.startsWith('.')) || !matchSegment(segment, entry.name)) continue;
      const name = join(directory, entry.name);
      if (final) names.push(name);
      else if (entry.isDirectory()) collectCommandGlob(name, parts, pos + 1, names);
    }
  }
}

function isMemoryResource(name) { return name.startsWith('mem://'); }
function isFileResource(name) { return name.startsWith('file://'); }
function filesystemPath(name) { return isFileResource(name) ? fileURLToPath(name) : name; }

function memoryResourceDirectory(memory, name) {
  if (memory.directories.has(name)) return true;
  let prefix = name;
  if (!prefix.endsWith('/')) prefix += '/';
  for (const path of memory.files.keys()) if (path.startsWith(prefix)) return true;
  for (const path of memory.directories) if (path.startsWith(prefix)) return true;
  return false;
}

function readResource(memory, name) {
  if (isMemoryResource(name)) {
    const data = memory.files.get(name);
    if (!data) throw Object.assign(new Error('memory resource does not exist'), { code: 'ENOENT' });
    return Promise.resolve(Buffer.from(data));
  }
  return readFile(filesystemPath(name));
}

function digestCacheDirectory() {
  if (env.KAME_DIGEST_CACHE === '0') return '';
  let base = '';
  if (process.platform === 'linux') base = env.XDG_CACHE_HOME || (env.HOME && join(env.HOME, '.cache'));
  if (process.platform === 'darwin' && env.HOME) base = join(env.HOME, 'Library', 'Caches');
  return base && isAbsolute(base) ? join(base, 'kame', 'digests') : '';
}

function digestIdentity(info) {
  // Same fixed-size, little-endian record as host/posix/digest_store.go.
  const identity = Buffer.allocUnsafe(44);
  identity.write('KDM1');
  [info.dev, info.ino, info.size, info.mtimeNs, info.ctimeNs].forEach((value, i) => {
    identity.writeBigUInt64LE(BigInt.asUintN(64, value), 4 + i * 8);
  });
  return identity;
}

async function readDigestRecord(path, identity) {
  try {
    const file = await open(path, fsConstants.O_RDONLY | fsConstants.O_NONBLOCK | fsConstants.O_NOFOLLOW);
    try {
      const info = await file.stat();
      const size = identity.length + 32;
      if (!info.isFile() || info.size !== size || info.uid !== process.getuid() || (info.mode & 0o022)) return;
      const record = Buffer.allocUnsafe(size);
      const { bytesRead } = await file.read(record, 0, size, 0);
      if (bytesRead === size && record.subarray(0, identity.length).equals(identity)) {
        return record.toString('hex', identity.length);
      }
    } finally { await file.close(); }
  } catch { /* Cache problems are misses. */ }
}

// Content observations return an exact SHA-256, not a stat-based cache key.
// Keep raw reads separate: only callers that need bytes materialize the file.
async function resourceDigest(memory, name, digestDirectory) {
  if (isMemoryResource(name)) {
    const data = memory.files.get(name);
    if (!data) throw Object.assign(new Error('memory resource does not exist'), { code: 'ENOENT' });
    return { sha256: createHash('sha256').update(data).digest('hex') };
  }
  // Recheck the opened descriptor: a regular file can be replaced by a FIFO after stat.
  const flags = process.platform === 'win32' ? 'r' : fsConstants.O_RDONLY | fsConstants.O_NONBLOCK;
  const filename = filesystemPath(name);
  const file = await open(filename, flags);
  try {
    const info = await file.stat({ bigint: Boolean(digestDirectory) });
    if (!info.isFile()) return false;
    let cachePath, identity;
    if (digestDirectory && isAbsolute(filename) && info.size >= 262144n) {
      // Match the native race window; same-tick writes can have identical metadata.
      const limit = (BigInt(Date.now()) - 2000n) * 1000000n;
      if (info.mtimeNs < limit && info.ctimeNs < limit) {
        identity = digestIdentity(info);
        cachePath = join(digestDirectory, createHash('sha256').update(filename).digest('hex'));
        const cached = await readDigestRecord(cachePath, identity);
        if (cached !== undefined) {
          const current = await file.stat({ bigint: true }).catch(() => null);
          if (current && digestIdentity(current).equals(identity)) return { sha256: cached };
        }
      }
    }
    const hash = createHash('sha256');
    const buffer = Buffer.allocUnsafe(65536);
    for (;;) {
      const { bytesRead } = await file.read(buffer, 0, buffer.length, null);
      if (!bytesRead) break;
      hash.update(buffer.subarray(0, bytesRead));
    }
    if (!cachePath) return { sha256: hash.digest('hex') };
    const digest = hash.digest();
    try {
      if (digestIdentity(await file.stat({ bigint: true })).equals(identity)) {
        await mkdir(digestDirectory, { recursive: true, mode: 0o700 });
        await writeFileAtomic(cachePath, Buffer.concat([identity, digest]), false, 0o600);
      }
    } catch { /* Reuse is optional; the digest is already available. */ }
    return { sha256: digest.toString('hex') };
  } finally { await file.close(); }
}

function statResource(memory, name, options, noFollow = false) {
  if (!isMemoryResource(name)) return (noFollow ? lstat : stat)(filesystemPath(name), options);
  if (memory.files.has(name)) {
    const data = memory.files.get(name);
    const stamp = memory.clock;
    return Promise.resolve({
      size: data.byteLength,
      mode: 0o100644,
      mtimeNs: stamp,
      isFile: () => true,
      isDirectory: () => false,
      isSymbolicLink: () => false,
    });
  }
  if (memoryResourceDirectory(memory, name)) {
    return Promise.resolve({ size: 0, mode: 0o040755, mtimeNs: memory.clock, isFile: () => false, isDirectory: () => true, isSymbolicLink: () => false });
  }
  throw Object.assign(new Error('memory resource does not exist'), { code: 'ENOENT' });
}

function resourceExists(memory, name) {
  if (isMemoryResource(name)) return memory.files.has(name) || memoryResourceDirectory(memory, name);
  return existsSync(filesystemPath(name));
}

function resourceWildcard(memory, pattern, command = false) {
  if (isMemoryResource(pattern)) {
    const matches = [...new Set([...memory.files.keys(), ...memory.directories])]
      .filter((name) => matchSegments(pattern, 0, name, 0));
    return matches.sort(comparePathBytes);
  }
  if (isFileResource(pattern)) {
    return wildcardPaths(filesystemPath(pattern), command).map((name) => pathToFileURL(name).href).sort(comparePathBytes);
  }
  const portable = (name) => process.platform === 'win32' ? name.replaceAll('\\', '/') : name;
  const prefix = portable(process.cwd()).replace(/\/$/, '') + '/';
  return wildcardPaths(pattern, command).map((name) => {
    const absolute = portable(resolve(name));
    return absolute.startsWith(prefix) && absolute.length > prefix.length
      ? './' + absolute.slice(prefix.length)
      : absolute;
  }).sort(comparePathBytes);
}

function comparePathBytes(left, right) {
  return Buffer.compare(Buffer.from(left), Buffer.from(right));
}

function declarationScan(payload) {
  return payload[0] === '\0' && payload[2] === '\0'
    ? { pattern: payload.slice(3), kinds: Number.parseInt(payload[1], 16) }
    : { pattern: payload, kinds: 1 };
}

async function declarationFiles(memory, pattern, kinds) {
  const candidates = resourceWildcard(memory, pattern);
  if (kinds === 15) return candidates;
  const files = [];
  for (const name of candidates) {
    try {
      const info = await statResource(memory, name, undefined, true);
      const kind = info.isSymbolicLink() ? 4 : info.isDirectory() ? 2 : info.isFile() ? 1 : 8;
      if (kinds & kind) files.push(name);
    } catch (error) {
      if (error.code !== 'ENOENT' && error.code !== 'ENOTDIR') throw error;
    }
  }
  return files;
}

function writeResource(memory, name, data) {
  if (isMemoryResource(name)) {
    memory.clock++;
    memory.files.set(name, Buffer.from(data));
    let parent = name.slice(0, name.lastIndexOf('/'));
    while (parent.startsWith('mem://') && parent.length >= 'mem://x'.length) {
      memory.directories.add(parent);
      const slash = parent.lastIndexOf('/');
      if (slash <= parent.indexOf('://') + 2) break;
      parent = parent.slice(0, slash);
    }
    return Promise.resolve();
  }
  return writeFileAtomic(filesystemPath(name), data);
}

function wildcardPaths(pattern, command = false) {
  while (pattern.startsWith('./')) pattern = pattern.slice(2);
  const names = [];
  const root = globRoot(pattern);
  if (root === pattern) {
    try { lstatSync(root); names.push(root); }
    catch (error) { if (error.code !== 'ENOENT' && error.code !== 'ENOTDIR') throw error; }
  } else if (command) {
    const tail = (root === '.' ? pattern : pattern.slice(root.length)).replace(/^\//, '');
    collectCommandGlob(root, tail.split('/'), 0, names);
    return [...new Set(names)];
  } else collectPaths(root, names);
  const matches = [];
  for (const name of names) {
    if (matchSegments(pattern, 0, name, 0)) matches.push(name.startsWith('/') ? name : `./${name}`);
  }
  return matches;
}

async function writeFileAtomic(name, data, durable = false, mode = 0o644) {
  name = filesystemPath(name);
  const directory = dirname(name);
  await mkdir(directory, { recursive: true });
  const staging = await mkdtemp(join(directory, '.kame-write-'));
  try {
    const temporary = join(staging, 'output');
    const file = await open(temporary, 'wx', mode);
    try {
      await file.writeFile(data);
      if (durable) await file.sync();
    } finally { await file.close(); }
    await rename(temporary, name);
  } finally {
    await rm(staging, { recursive: true, force: true });
  }
}

function isExecutable(file) {
  try {
    const info = statSync(file);
    return info.isFile() && (info.mode & 0o111) !== 0;
  } catch {
    return false;
  }
}

function resolveTool(name, overrides = [], cache) {
  if (cache?.has(name)) return cache.get(name);
  const identity = name;
  const prefix = `${name}=`;
  for (let i = overrides.length - 1; i >= 0; i--) {
    if (overrides[i].startsWith(prefix)) { name = overrides[i].slice(prefix.length); break; }
  }
  let selected = '';
  if (name.includes('/')) {
    const absolute = resolve(process.cwd(), name);
    if (isExecutable(absolute)) selected = absolute;
  } else if (name) {
    for (const directory of (env.PATH ?? '').split(':')) {
      const candidate = resolve(process.cwd(), directory, name);
      if (isExecutable(candidate)) { selected = candidate; break; }
    }
  }
  cache?.set(identity, selected);
  return selected;
}

function readStdin() {
  return new Promise((resolveRead) => {
    const chunks = [];
    process.stdin.on('data', (chunk) => chunks.push(chunk));
    process.stdin.on('end', () => resolveRead(Buffer.concat(chunks).toString('utf8')));
  });
}

const REQUIRED_EXPORTS = [
  'memory',
  'kame_wasm_abi_version',
  'kame_wasm_alloc',
  'kame_wasm_free',
  'kame_wasm_copy',
  'kame_wasm_instance_create',
  'kame_wasm_instance_free',
  'kame_wasm_source_compile',
  'kame_wasm_register_plugins',
  'kame_wasm_set_source_name',
  'kame_wasm_parse',
  'kame_wasm_format',
  'kame_wasm_cli',
  'kame_wasm_present',
  'kame_wasm_present_observe',
  'kame_wasm_work_prepare',
  'kame_wasm_target_operands',
  'kame_wasm_expression_begin',
  'kame_wasm_expression_cancel',
  'kame_wasm_expression_effect_kind',
  'kame_wasm_expression_effect_length',
  'kame_wasm_expression_effect_copy',
  'kame_wasm_set_forwarding',
  'kame_wasm_set_directory',
  'kame_wasm_target_begin',
  'kame_wasm_prepare',
  'kame_wasm_plan',
  'kame_wasm_graph',
  'kame_wasm_tools',
  'kame_wasm_set_tool_path',
  'kame_wasm_tools_check',
  'kame_wasm_inspection_grant',
  'kame_wasm_step',
  'kame_wasm_next_event_header',
  'kame_wasm_next_request_kind',
  'kame_wasm_next_request_id',
  'kame_wasm_next_request_data_length',
  'kame_wasm_request_data_copy',
  'kame_wasm_next_request_key_length',
  'kame_wasm_request_key_copy',
  'kame_wasm_next_request_record_length',
  'kame_wasm_request_record_copy',
  'kame_wasm_event_payload_copy',
  'kame_wasm_complete_bytes',
  'kame_wasm_complete_text',
  'kame_wasm_complete_nil',
  'kame_wasm_complete_json',
  'kame_wasm_complete_failure',
  'kame_wasm_result_copy',
  'kame_wasm_result_kind',
  'kame_wasm_target_event',
  'kame_wasm_process_started',
  'kame_wasm_process_exited_request',
  'kame_wasm_process_retain_limit',
  'kame_wasm_process_stream',
  'kame_wasm_process_terminal',
  'kame_wasm_declaration_predicate',
  'kame_wasm_composition_condition',
  'kame_wasm_instance_diagnostic_length',
  'kame_wasm_instance_diagnostic_copy',
  'kame_wasm_instance_diagnostic_span',
  'kame_wasm_watch_begin',
  'kame_wasm_watch_invalidate',
  'kame_wasm_watch_state',
  'kame_wasm_watch_glob_fingerprint',
  'kame_wasm_declaration_state',
  'kame_wasm_declaration_fingerprint',
  'kame_wasm_watch_cancel_message',
  'kame_wasm_watch_cancel',
];

class Module {
  constructor(exports, path, compiled, resources) {
    this.exports = exports;
    this.path = path;
    this.compiled = compiled;
    this.resources = resources;
    this.scratchBuffers = new Map();
    this.cacheLeases = new Map();
    this.processGroups = new Map();
    this.cacheWrites = new Map();
  }

  static async load(path = wasmPath) {
    let bytes;
    try {
      bytes = await readFile(path);
    } catch (error) {
      throw Object.assign(new Error(`cannot read ${path}: ${error.message}`), { code: 'FS_ERR' });
    }
    const resources = { files: new Map(), directories: new Set(), clock: 0n };
    return Module.instantiate(path, await WebAssembly.compile(bytes), resources);
  }

  fresh() {
    // Fresh reactors for one client still use the client's resource host.
    return Module.instantiate(this.path, this.compiled, this.resources);
  }

  static async instantiate(path, compiled, resources) {
    let wasi;
    const imports = {};
    if (WebAssembly.Module.imports(compiled).some(entry => entry.module === 'wasi_snapshot_preview1')) {
      // Loading Node's bundled runtime emits a dependency warning on stderr.
      // Suppress only that exact notice, synchronously during the first load,
      // so CLI diagnostics and embedders' warning handling remain unchanged.
      const emitWarning = process.emitWarning;
      let WASI;
      try {
        process.emitWarning = function (warning, type, ...rest) {
          if (type === 'ExperimentalWarning' && warning === 'WASI is an experimental feature and might change at any time') return;
          return emitWarning.call(this, warning, type, ...rest);
        };
        ({ WASI } = createRequire(import.meta.url)('node:wasi'));
      } finally {
        process.emitWarning = emitWarning;
      }
      // Filesystem, environment and process authority stays in the explicit
      // Kame host protocol. The Go runtime needs only an empty WASI reactor.
      wasi = new WASI({ version: 'preview1', returnOnExit: true, args: [], env: {}, preopens: {} });
      imports.wasi_snapshot_preview1 = wasi.wasiImport;
    }
    const instance = await WebAssembly.instantiate(compiled, imports);
    wasi?.initialize(instance);
    const exports = instance.exports;
    const missing = REQUIRED_EXPORTS.filter((name) => !(name in exports));
    if (missing.length !== 0) throw Object.assign(new Error(`WASM ABI is incomplete: missing ${missing.join(', ')}`), { code: 'FEATURE_UNSUP' });
    if (exports.kame_wasm_abi_version() !== 1) throw Object.assign(new Error('unsupported WASM ABI schema'), { code: 'FEATURE_UNSUP' });
    return new Module(exports, path, compiled, resources);
  }

  abiInfo() {
    return { schema: this.exports.kame_wasm_abi_version(), stage: STAGE, wasm: this.path, exports: Object.keys(this.exports).sort() };
  }

  allocate(size, alignment = 1) {
    const pointer = this.exports.kame_wasm_alloc(size, alignment);
    if (pointer === 0) throw Object.assign(new Error(`WASM allocation failed for ${size} bytes`), { code: 'NO_MEMORY' });
    return pointer;
  }

  // ABI calls copy these inputs before returning. Separate slots keep fields
  // that are passed together alive. Replaced buffers are returned to the host
  // allocator; retained capacity is bounded by each slot's largest request.
  scratch(name, size, alignment = 1) {
    let buffer = this.scratchBuffers.get(name);
    if (!buffer || buffer.capacity < size) {
      const capacity = Math.max(64, 2 ** Math.ceil(Math.log2(Math.max(1, size))));
      const previous = buffer;
      buffer = { pointer: this.allocate(capacity, alignment), capacity };
      if (previous) this.exports.kame_wasm_free(previous.pointer, previous.capacity);
      this.scratchBuffers.set(name, buffer);
    }
    return buffer.pointer;
  }

  write(bytes, slot) {
    if (typeof slot !== 'string') throw new TypeError('ABI writes require a distinct scratch slot');
    const data = typeof bytes === 'string' ? new TextEncoder().encode(bytes) : bytes;
    const pointer = this.scratch(slot, data.length || 1);
    new Uint8Array(this.exports.memory.buffer, pointer, data.length).set(data);
    return { pointer, length: data.length };
  }

  decode(pointer, length) {
    return new TextDecoder().decode(new Uint8Array(this.exports.memory.buffer, pointer, length));
  }

  instanceDiagnostic(instance) {
    const length = this.exports.kame_wasm_instance_diagnostic_length(instance);
    if (length === 0) return null;
    const pointer = this.scratch('diagnostic', length || 1);
    if (this.exports.kame_wasm_instance_diagnostic_copy(instance, pointer, length) !== 0) return null;
    return this.decode(pointer, length);
  }

  instanceDiagnosticSpan(instance) {
    const startPointer = this.scratch('spanStart', 4, 4);
    const endPointer = this.scratch('spanEnd', 4, 4);
    if (this.exports.kame_wasm_instance_diagnostic_span(instance, startPointer, endPointer) !== 0) return null;
    const view = new DataView(this.exports.memory.buffer);
    return { start: view.getInt32(startPointer, true), end: view.getInt32(endPointer, true) };
  }

  // compileFailure builds the error for a source_compile failure, carrying the
  // diagnostic's source span when the ABI reports one.
  compileFailure(instance, fallbackCode) {
    const error = diagnosticError(this.instanceDiagnostic(instance), fallbackCode);
    const span = this.instanceDiagnosticSpan(instance);
    if (span !== null) error.span = span;
    // Failed portable registration can expose several authored diagnostics.
    try {
      const bytes = this.copyQuery((handle, dst, capacity, length) => this.exports.kame_wasm_target_event(handle, dst, capacity, length), instance);
      if (bytes.length) error.diagnostics = this.decode0(bytes).trim().split('\n').map((line) => JSON.parse(line).diagnostic);
    } catch { /* source_compile can fail before a runtime exists. */ }
    return error;
  }

  completeJSON(instance, request, value) {
    const bytes = new TextEncoder().encode(encodeJSON(value));
    const pointer = this.scratch('completeJSON', bytes.length || 1);
    new Uint8Array(this.exports.memory.buffer, pointer, bytes.length).set(bytes);
    return this.exports.kame_wasm_complete_json(instance, request, pointer, bytes.length);
  }

  // completeInt completes with an exact 64-bit integer. The digits are built
  // from a BigInt so large nanosecond clocks do not lose precision.
  completeInt(instance, request, value) {
    const bytes = new TextEncoder().encode(String(value));
    const pointer = this.scratch('completeInt', bytes.length || 1);
    new Uint8Array(this.exports.memory.buffer, pointer, bytes.length).set(bytes);
    return this.exports.kame_wasm_complete_json(instance, request, pointer, bytes.length);
  }

  completeFailure(instance, request, code, message) {
    const codeBytes = this.write(code, 'failureCode');
    const messageBytes = this.write(message, 'failureMessage');
    return this.exports.kame_wasm_complete_failure(instance, request, codeBytes.pointer, codeBytes.length, messageBytes.pointer, messageBytes.length);
  }

  // Try the retained capacity first so repeatable queries serialize only once.
  copyQuery(call, instance) {
    const lengthPointer = this.scratch('queryLength', 4, 4);
    const available = this.scratchBuffers.get('queryOutput');
    let output = available?.pointer ?? 0;
    let status = call(instance, output, available?.capacity ?? 0, lengthPointer);
    if (status === 3) {
      const required = new DataView(this.exports.memory.buffer, lengthPointer, 4).getUint32(0, true);
      output = this.scratch('queryOutput', required || 1);
      status = call(instance, output, required, lengthPointer);
    }
    if (status !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'EXPR_INVALID');
    const length = new DataView(this.exports.memory.buffer, lengthPointer, 4).getUint32(0, true);
    return new Uint8Array(this.exports.memory.buffer, output, length).slice();
  }

  async copyInspectionQuery(call, instance, context) {
    const lengthPointer = this.allocate(4, 4);
    let output = 0, capacity = 0;
    try {
      for (;;) {
        const query = call(instance, output, capacity, lengthPointer);
        if (query === 0) {
          const length = new DataView(this.exports.memory.buffer, lengthPointer, 4).getUint32(0, true);
          return new Uint8Array(this.exports.memory.buffer, output, length).slice();
        }
        if (query === 3) {
          if (output) this.exports.kame_wasm_free(output, capacity || 1);
          output = 0;
          capacity = new DataView(this.exports.memory.buffer, lengthPointer, 4).getUint32(0, true);
          output = this.allocate(capacity || 1);
          continue;
        }
        if (query !== 6) throw diagnosticError(this.instanceDiagnostic(instance), `inspection query failed (${query})`);
        if (this.exports.kame_wasm_step(instance) !== 1) throw Object.assign(new Error('inspection host request unavailable'), { code: 'HOST_FAIL' });
        if (await this.service(instance, context) !== 0) throw Object.assign(new Error('inspection host completion failed'), { code: 'HOST_FAIL' });
      }
    } finally {
      if (output) this.exports.kame_wasm_free(output, capacity || 1);
      this.exports.kame_wasm_free(lengthPointer, 4);
    }
  }

  async declarationPredicate(descriptor) {
    return this.configurationCondition(descriptor, this.exports.kame_wasm_declaration_predicate);
  }

  async compositionCondition(descriptor, context, observe) {
    return this.configurationCondition(descriptor, this.exports.kame_wasm_composition_condition, context, observe);
  }

  async configurationCondition(descriptor, query, context, observe) {
    const instance = this.exports.kame_wasm_instance_create();
    if (instance === 0n) throw Object.assign(new Error('cannot create WASM instance'), { code: 'NO_MEMORY' });
    try {
      if (context) {
        if (this.exports.kame_wasm_source_compile(instance, 0, 0) !== 0) throw this.compileFailure(instance, 'PARSE_ERR');
        const directory = this.write(descriptor.directory, 'conditionDirectory');
        if (this.exports.kame_wasm_set_directory(instance, directory.pointer, directory.length) !== 0 || this.exports.kame_wasm_set_forwarding(instance, 1) !== 0) throw this.compileFailure(instance, 'HOST_FAIL');
        this.inspectionGrant(instance, '', '');
        for (const grant of context.portableGrants ?? []) {
          if (grant.names.length === 0) this.inspectionGrant(instance, grant.capability, '');
          else for (const name of grant.names) this.inspectionGrant(instance, grant.capability, name);
        }
      }
      const bytes = this.write(JSON.stringify(descriptor), 'conditionDescriptor');
      const read = (handle, dst, capacity, length) => query(handle, bytes.pointer, bytes.length, dst, capacity, length);
      const result = context ? await this.copyInspectionQuery(read, instance, { ...context, registeringDeclarations: true }) : this.copyQuery(read, instance);
      return new TextDecoder().decode(result) === 'true';
    } catch (error) {
      const text = this.instanceDiagnostic(instance);
      if (text?.trimStart().startsWith('{')) {
        const detail = JSON.parse(text).diagnostic;
        if (detail) throw Object.assign(diagnosticError(`${detail.code}: ${detail.message}`, detail.code), { span: detail.span, diagnostics: [detail] });
      }
      throw error;
    } finally {
      try {
        if (observe) {
          const snapshots = this.copyQuery((handle, dst, capacity, length) =>
            this.exports.kame_wasm_declaration_state(handle, dst, capacity, length), instance);
          observe(JSON.parse(this.decode0(snapshots)));
        }
      } finally { this.exports.kame_wasm_instance_free(instance); }
    }
  }

  present(snapshot) {
    const temporary = this.presentationInstance === undefined;
    const instance = temporary ? this.exports.kame_wasm_instance_create() : this.presentationInstance;
    if (instance === 0n) throw Object.assign(new Error('cannot create presentation instance'), { code: 'NO_MEMORY' });
    try {
      const input = this.write(JSON.stringify({ ...snapshot, nowNS: Math.round(performance.now() * 1e6) }), 'presentationInput');
      return this.decode0(this.copyQuery((handle, dst, capacity, length) => this.exports.kame_wasm_present(handle, input.pointer, input.length, dst, capacity, length), instance));
    } finally { if (temporary) this.exports.kame_wasm_instance_free(instance); }
  }

  beginPresentation() {
    this.presentationInstance = this.exports.kame_wasm_instance_create();
    if (this.presentationInstance === 0n) { this.presentationInstance = undefined; throw Object.assign(new Error('cannot create presentation instance'), { code: 'NO_MEMORY' }); }
  }

  endPresentation() {
    if (this.presentationInstance === undefined) return;
    this.exports.kame_wasm_instance_free(this.presentationInstance);
    this.presentationInstance = undefined;
  }

  observePresentation(event, scope = 0n) {
    const input = this.write(JSON.stringify(event), 'presentationEvent');
    const status = this.exports.kame_wasm_present_observe(this.presentationInstance, scope, BigInt(Math.round(performance.now() * 1e6)), input.pointer, input.length);
    if (status !== 0) throw diagnosticError(this.instanceDiagnostic(this.presentationInstance), 'HOST_FAIL');
  }

  async parseCLI(command, args) {
    const instance = this.exports.kame_wasm_instance_create();
    if (instance === 0n) throw Object.assign(new Error('cannot create WASM instance'), { code: 'NO_MEMORY' });
    try {
      const commandBytes = this.write(command, 'command');
      const argsBytes = this.write(args.join('\u0000'), 'commandArgs');
      const call = (handle, dst, dstLen, lengthPointer) => this.exports.kame_wasm_cli(handle, commandBytes.pointer, commandBytes.length, argsBytes.pointer, argsBytes.length, dst, dstLen, lengthPointer);
      return JSON.parse(this.decode0(this.copyQuery(call, instance)));
    } finally {
      this.exports.kame_wasm_instance_free(instance);
    }
  }

  async service(instance, context) {
    const header = this.scratch('requestHeader', 48, 8);
    if (this.exports.kame_wasm_next_event_header(instance, header, 48) !== 0) throw Object.assign(new Error('request header unavailable'), { code: 'HOST_FAIL' });
    const view = new DataView(this.exports.memory.buffer, header, 48);
    const request = view.getBigUint64(20, true);
    const payloadLength = view.getUint32(44, true);
    const kind = this.exports.kame_wasm_next_request_kind(instance);
    // Raw engine identity is distinct from the opaque ABI completion handle.
    // Read it while pinned; handle slots may be retired/reused after detach.
    const rawRequest = this.exports.kame_wasm_next_request_id(instance);
    const isProcess = [3, 13, 14, 15, 16, 32, 33, 34, 35, 36, 37, 38].includes(kind);
    const finalizationActive = this.exports.kame_wasm_finalization_tick?.(instance, process.hrtime.bigint(), 0) === 1;
    const cleanupMS = Number(this.exports.kame_wasm_finalization_budget?.(instance, 0) ?? 0n);
    let data = null;
    if (kind === 2) {
      const dataLength = this.exports.kame_wasm_next_request_data_length(instance);
      const dataPointer = this.scratch('requestData', dataLength || 1);
      if (this.exports.kame_wasm_request_data_copy(instance, dataPointer, dataLength) !== 0) throw Object.assign(new Error('request data copy failed'), { code: 'HOST_FAIL' });
      data = new Uint8Array(this.exports.memory.buffer, dataPointer, dataLength).slice();
    }
    let key = null;
    let record = null;
    if (kind === 10 || kind === 11 || kind === 12 || kind === 24 || kind === 25) {
      const keyLength = this.exports.kame_wasm_next_request_key_length(instance);
      const keyPointer = this.scratch('requestKey', keyLength || 1);
      if (this.exports.kame_wasm_request_key_copy(instance, keyPointer, keyLength) !== 0) throw Object.assign(new Error('cache key copy failed'), { code: 'HOST_FAIL' });
      key = new Uint8Array(this.exports.memory.buffer, keyPointer, keyLength).slice();
      if (kind === 11) {
        const recordLength = this.exports.kame_wasm_next_request_record_length(instance);
        const recordPointer = this.scratch('requestRecord', recordLength || 1);
        if (this.exports.kame_wasm_request_record_copy(instance, recordPointer, recordLength) !== 0) throw Object.assign(new Error('cache record copy failed'), { code: 'HOST_FAIL' });
        record = new Uint8Array(this.exports.memory.buffer, recordPointer, recordLength).slice();
      }
    }
    const payloadPointer = this.scratch('requestPayload', payloadLength || 1);
    if (this.exports.kame_wasm_event_payload_copy(instance, payloadPointer, payloadLength) !== 0) throw Object.assign(new Error('request payload copy failed'), { code: 'HOST_FAIL' });
    const payload = this.decode(payloadPointer, payloadLength);
    if (context.concurrent && this.exports.kame_wasm_request_detach(instance, request) !== 0) throw Object.assign(new Error('cannot unpin host request'), { code: 'HOST_FAIL' });
    const owner = `${instance}:${rawRequest}`;
    const group = isProcess ? { children: new Set(), stages: new Map() } : undefined;
    if (group) {
      group.ready = new Promise((resolve) => { group.markReady = resolve; });
      group.stageReady = new Promise((resolve) => { group.markStageReady = resolve; });
      this.processGroups.set(owner, group);
    }
    let cleanupTimer;
    let notifyCancellation;
    const bodySignal = context.signal;
    context = { ...context, finalizationActive };
    if (finalizationActive && cleanupMS === 0 && bodySignal) {
      notifyCancellation = () => this.exports.kame_wasm_finalization_tick(instance, process.hrtime.bigint(), 1);
      bodySignal.addEventListener('abort', notifyCancellation, { once: true });
      if (bodySignal.aborted) notifyCancellation();
    }
    if (cleanupMS !== 0 && kind !== 23) {
      const cleanup = new AbortController();
      if (cleanupMS < 0) cleanup.abort();
      else cleanupTimer = setTimeout(() => cleanup.abort(), cleanupMS);
      // Only runtime-designated cleanup is shielded. All host policy and grants
      // are inherited unchanged; this signal does not authorize other work.
      context = { ...context, signal: cleanup.signal, timeoutMS: Math.max(1, cleanupMS), finalizing: true };
    }
    // Copy and detach before yielding: another completion can change the ABI's
    // current request while public output waits for its reader.
    try {
      if (kind !== 23 && kind !== 41 && kind !== 44) await waitOutputReady(context.signal);
      return await this.dispatch(instance, request, kind, payload, data, context, key, record, rawRequest);
    } catch (error) {
      const expired = cleanupMS !== 0 && context.signal?.aborted;
      return this.completeFailure(instance, request, expired ? 'FINALIZE_TIMEOUT' : error.code ?? 'HOST_FAIL', expired ? 'cleanup deadline expired' : error.message ?? 'host request failed');
    } finally {
      clearTimeout(cleanupTimer);
      if (notifyCancellation) bodySignal.removeEventListener('abort', notifyCancellation);
      if (group) {
        group.markReady();
        group.markStageReady();
        this.processGroups.delete(owner);
      }
    }
  }

  async dispatch(instance, request, kind, payload, data, context, key, record, rawRequest) {
    const grants = context.grants;
    if (kind === 42 && context.api && !pathGranted(payload, context.sourceRoots)) {
      return this.completeFailure(instance, request, 'CAP_DENIED', 'read access denied for authored source');
    }
    if (kind === 46) {
      let operation;
      try { operation = parseStageExchange(payload); }
      catch { return this.completeFailure(instance, request, 'EXPR_INVALID', 'invalid process stage exchange'); }
      const owner = `${instance}:${operation.process}`;
      const group = this.processGroups.get(owner);
      if (group) await group.stageReady;
      if (!this.processGroups.has(owner)) return this.exports.kame_wasm_complete_nil(instance, request);
      const stage = group.stages.get(operation.stage);
      if (!stage) return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid process stage endpoint');
      const result = await stage.exchange(operation);
      if (result === null) return this.exports.kame_wasm_complete_nil(instance, request);
      if (result === true) return this.completeJSON(instance, request, true);
      const encoded = this.write(result, 'stageBytes');
      return this.exports.kame_wasm_complete_bytes(instance, request, encoded.pointer, encoded.length);
    }
    if (kind === 40 || kind === 41) {
      let input;
      try { input = JSON.parse(payload); } catch { return this.completeFailure(instance, request, 'EXPR_INVALID', 'invalid record reader'); }
      if (!Number.isSafeInteger(input?.reader) || input.reader <= 0) return this.completeFailure(instance, request, 'EXPR_INVALID', 'invalid record reader identity');
      this.recordReaders ??= new Map();
      const owner = `${instance}:${input.reader}`;
      if (kind === 41) {
        this.closeRecordReader(owner);
        return this.exports.kame_wasm_complete_nil(instance, request);
      }
      const stdin = input.stdin === true;
      if ((input.stdin !== undefined && typeof input.stdin !== 'boolean') || typeof input.path !== 'string' || input.path.includes('\0') || (stdin ? input.path !== '' : !input.path) || ![0, 10].includes(input.delimiter)) return this.completeFailure(instance, request, 'EXPR_INVALID', 'invalid record source or delimiter');
      const name = stdin ? '' : resolve(context.cwd ?? process.cwd(), filesystemPath(input.path));
      if (!stdin && (!grants.read || !pathGranted(name, context.readRoots))) return this.deny(instance, request, 'read');
      if (stdin && (!Number.isSafeInteger(context.inputFD) || context.inputFD < 0)) return this.completeFailure(instance, request, 'FEATURE_UNSUP', 'no invocation input was supplied');
      const claim = stdin ? this.stdinRecordReaders?.get(context.inputFD) : undefined;
      if (claim && claim !== owner) return this.completeFailure(instance, request, 'KASH_DOUBLE_CONSUME', 'invocation input already has an active record reader');
      let cursor = this.recordReaders.get(owner);
      if (cursor && (cursor.name !== name || cursor.delimiter !== input.delimiter || Boolean(cursor.stdin) !== stdin || (stdin && cursor.inputFD !== context.inputFD))) return this.completeFailure(instance, request, 'EXPR_INVALID', 'record reader source changed');
      try {
        if (!cursor) {
          if (stdin) cursor = this.openStdinRecord(context.inputFD, input.delimiter, owner);
          else {
            const fd = openSync(name, fsConstants.O_RDONLY | fsConstants.O_NONBLOCK);
            try { if (!fstatSync(fd).isFile()) throw new Error('record source must be a regular file'); }
            catch (error) { closeSync(fd); throw error; }
            cursor = { fd, name, delimiter: input.delimiter, offset: 0, buffer: Buffer.alloc(65537) };
          }
          this.recordReaders.set(owner, cursor);
        }
        let size = stdin ? await this.readStdinRecord(cursor, context) : 0;
        while (!stdin && size < cursor.buffer.length) {
          const count = readSync(cursor.fd, cursor.buffer, size, Math.min(4096, cursor.buffer.length - size), cursor.offset);
          if (count === 0) break;
          const end = cursor.buffer.indexOf(input.delimiter, size);
          if (end >= size && end < size + count) {
            cursor.offset += end - size + 1;
            size = end + 1;
            break;
          }
          size += count;
          cursor.offset += count;
        }
        if (size > 65536) return this.completeFailure(instance, request, 'KASH_RECORD_LIMIT', 'record exceeds 64 KiB');
        if (size === 0) return this.exports.kame_wasm_complete_nil(instance, request);
        const pointer = this.scratch('recordBytes', size);
        new Uint8Array(this.exports.memory.buffer, pointer, size).set(cursor.buffer.subarray(0, size));
        return this.exports.kame_wasm_complete_text(instance, request, pointer, size);
      } catch (error) {
        this.closeRecordReader(owner);
        return this.completeFailure(instance, request, ['FEATURE_UNSUP', 'EXEC_CANCELLED', 'RECIPE_TIMEOUT', 'KASH_RECORD_LIMIT'].includes(error.code) ? error.code : 'FS_ERR', `cannot read record source: ${error.message}`);
      }
    }
    if (kind === 39) {
      if (!grants.read || !grants.write) return this.deny(instance, request);
      let paths;
      try { paths = JSON.parse(payload); } catch { return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid publication paths'); }
      if (typeof paths?.staged !== 'string' || typeof paths?.destination !== 'string') return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid publication paths');
      for (const [capability, names] of [['read', [paths.staged]], ['write', [paths.staged, paths.destination]]]) {
        const roots = context[`${capability}Roots`];
        if (roots != null && names.some(name => !pathGranted(resolve(context.cwd ?? process.cwd(), filesystemPath(name)), roots))) return this.deny(instance, request, capability);
      }
    }
    if (kind === 26) return this.pluginCallback(instance, request, payload, context);
    if (context.hostRequest && [1, 2, 3, 4, 5, 6, 7, 13, 14, 15, 16, 18, 32, 33, 34, 35, 36, 37, 38, 39, 42, 45, 48].includes(kind)) {
      const response = await this.customHostRequest(instance, request, kind, payload, data, context, key, record);
      if (response !== undefined) return response;
    }
    if (kind === 24) {
      const owner = this.cacheLeaseKey(instance, key);
      if (!this.cacheLeases.has(owner)) {
        // Publish acquisition before yielding, so unlock/cleanup also waits for
        // an acquisition racing cancellation and duplicate acquire requests.
        this.cacheLeases.set(owner, acquireCacheLock(key, context));
      }
      try { await this.cacheLeases.get(owner); }
      catch (error) { return this.completeFailure(instance, request, error.code ?? 'FS_ERR', `cannot acquire cache lock: ${error.message}`); }
      return this.exports.kame_wasm_complete_nil(instance, request);
    }
    if (kind === 25) {
      await this.releaseCacheLease(instance, key);
      return this.exports.kame_wasm_complete_nil(instance, request);
    }
    if (kind === 22) {
      const milliseconds = Number(payload);
      if (!Number.isSafeInteger(milliseconds) || milliseconds < 0 || milliseconds > 60000) return this.completeFailure(instance, request, 'EXPR_INVALID', 'invalid service timer');
      if (context.signal?.aborted) return this.completeFailure(instance, request, 'EXEC_CANCELLED', 'invocation cancelled');
      await new Promise((resolveTimer) => {
        let timer;
        const cancelled = () => { clearTimeout(timer); resolveTimer(); };
        timer = setTimeout(() => { context.signal?.removeEventListener('abort', cancelled); resolveTimer(); }, milliseconds);
        context.signal?.addEventListener('abort', cancelled, { once: true });
      });
      if (context.signal?.aborted) return this.completeFailure(instance, request, 'EXEC_CANCELLED', 'invocation cancelled');
      return this.exports.kame_wasm_complete_nil(instance, request);
    }
    if (kind === 23) {
      let processRequest;
      let graceMS;
      try {
        const cancellation = JSON.parse(payload);
        processRequest = BigInt(cancellation.id);
        graceMS = cancellation.graceMS;
      } catch { return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid process cancellation request'); }
      if (!Number.isSafeInteger(graceMS) || graceMS < 0 || graceMS > 60000) return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid process cancellation grace period');
      await cancelProcessGroup(this.processGroups.get(`${instance}:${processRequest}`), graceMS);
      return this.exports.kame_wasm_complete_nil(instance, request);
    }
    if (kind === 44) {
      const match = /^(\d+):(SIG[A-Z][A-Z0-9]*|[1-9]\d?)$/.exec(payload);
      if (!match) return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid process signal request');
      const [, processRequest, selector] = match;
      const signal = selector.startsWith('SIG') ? osConstants.signals[selector] : Number(selector);
      if (!signal || signal > 64) return this.completeFailure(instance, request, 'FEATURE_UNSUP', 'process signal unavailable');
      const group = this.processGroups.get(`${instance}:${BigInt(processRequest)}`);
      if (group) {
        await group.ready;
        await Promise.all([...group.children].map((child) => signalProcessTree(child, signal)));
      }
      return this.exports.kame_wasm_complete_nil(instance, request);
    }
    if (kind === 27 || kind === 28 || kind === 29) {
      if (kind === 27 && !grants.read) return this.deny(instance, request, 'read');
      if (kind === 29) {
        try {
          if ((await statResource(this.resources, payload, undefined, true)).isSymbolicLink()) {
            const bytes = await readlink(filesystemPath(payload), { encoding: 'buffer' });
            if (bytes.length >= 65536) throw new Error('link target too large');
            const target = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes);
            return this.completeJSON(instance, request, { link: target });
          }
        } catch (error) {
          if (error.code !== 'ENOENT' && error.code !== 'ENOTDIR') return this.completeFailure(instance, request, 'FS_ERR', 'cannot inspect output');
        }
      }
      let info;
      try { info = await statResource(this.resources, payload); }
      catch (error) {
        if (error.code === 'ENOENT' || error.code === 'ENOTDIR') return this.exports.kame_wasm_complete_nil(instance, request);
        if (kind === 27) {
          try { if ((await statResource(this.resources, payload, undefined, true)).isSymbolicLink()) return this.completeJSON(instance, request, false); } catch {}
        }
        return this.completeFailure(instance, request, 'FS_ERR', 'cannot stat file');
      }
      if (!info.isFile()) return this.completeJSON(instance, request, false);
      // The host supplies content identity, never a freshness decision. Hash
      // bounded chunks instead of copying executables into the instance heap.
      let digest;
      try { digest = await resourceDigest(this.resources, payload, context.digestDirectory); }
      catch { return this.completeJSON(instance, request, true); }
      return this.completeJSON(instance, request, digest);
    }
    if (kind === 19) return this.completeJSON(instance, request, resourceExists(this.resources, payload));
    if (kind === 18) {
      // The engine shares this observation; a new request is revalidation.
      const resolved = resolveTool(payload);
      if (!resolved) return this.completeFailure(instance, request, 'TOOL_MISSING', `cannot resolve tool: ${payload}`);
      return this.completeJSON(instance, request, resolved);
    }
    if (kind === 1 || kind === 42) {
      if (kind === 1 && !grants.read) return this.deny(instance, request, 'read');
      try {
        const sources = kind === 42 && context.registeringDeclarations ? context.declarationSources : undefined;
        let read = sources?.get(payload);
        if (!read) {
          read = readResource(this.resources, payload);
          sources?.set(payload, read);
        }
        const bytes = await read;
        const pointer = this.scratch('fileRead', bytes.length || 1);
        new Uint8Array(this.exports.memory.buffer, pointer, bytes.length).set(bytes);
        return this.exports.kame_wasm_complete_bytes(instance, request, pointer, bytes.length);
      } catch (error) {
        if (kind === 42 && error.code === 'ENOENT') return this.exports.kame_wasm_complete_nil(instance, request);
        return this.completeFailure(instance, request, 'FS_ERR', context.inspection ? 'cannot read file' : `cannot read file: ${error.message}`);
      }
    }
    if (kind === 5 || kind === 30) {
      if (!grants.read) return this.deny(instance, request, 'read');
      try {
        const info = await statResource(this.resources, payload, undefined, kind === 30);
        const result = { name: payload, size: info.size, mode: info.mode, dir: info.isDirectory() };
        if (kind === 30) { result.link = info.isSymbolicLink(); result.regular = info.isFile(); }
        return this.completeJSON(instance, request, result);
      } catch (error) {
        if (kind === 30 && error.code === 'ENOENT') return this.exports.kame_wasm_complete_nil(instance, request);
        return this.completeFailure(instance, request, 'FS_ERR', context.inspection ? 'cannot stat file' : `cannot stat file: ${error.message}`);
      }
    }
    if (kind === 43) {
      let directory = false;
      try { directory = (await statResource(this.resources, payload)).isDirectory(); } catch {}
      return this.completeJSON(instance, request, directory);
    }
    if (kind === 31) {
      if (!grants.read) return this.deny(instance, request, 'read');
      try {
        if (isMemoryResource(payload)) throw new Error('memory resources have no links');
        const bytes = await readlink(filesystemPath(payload), { encoding: 'buffer' });
        if (bytes.length >= 65536) throw new Error('link target too large');
        const target = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes);
        return this.completeJSON(instance, request, target);
      } catch { return this.completeFailure(instance, request, 'FS_ERR', 'cannot read symbolic link'); }
    }
    if (kind === 20) {
      let paths;
      try { paths = JSON.parse(payload); } catch { return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid file metadata request'); }
      if (!Array.isArray(paths) || paths.some((name) => typeof name !== 'string' || name.includes('\0'))) return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid file metadata paths');
      const times = [];
      for (const name of paths) {
        try { times.push((await statResource(this.resources, name, { bigint: true })).mtimeNs.toString()); }
        catch { times.push(null); }
      }
      return this.completeJSON(instance, request, times);
    }
    if (kind === 7 || kind === 17) {
      if (kind === 7 && !grants.read) return this.deny(instance, request, 'read');
      try {
        await statResource(this.resources, payload);
        return this.completeJSON(instance, request, true);
      } catch (error) {
        if (error.code === 'ENOENT' || error.code === 'ENOTDIR') return this.completeJSON(instance, request, false);
        return this.completeFailure(instance, request, 'FS_ERR', 'cannot stat file');
      }
    }
    if (kind === 6 || kind === 48) {
      if (!grants.read) return this.deny(instance, request, 'read');
      try { return this.completeJSON(instance, request, resourceWildcard(this.resources, payload, kind === 48)); }
      catch { return this.completeFailure(instance, request, 'FS_ERR', 'cannot traverse wildcard path'); }
    }
    if (kind === 45) {
      if (!grants.read) return this.deny(instance, request, 'read');
      try {
        let snapshot = context.declarationScans?.get(payload);
        if (!snapshot) {
          const { pattern, kinds } = declarationScan(payload);
          snapshot = declarationFiles(this.resources, pattern, kinds);
          context.declarationScans?.set(payload, snapshot);
        }
        return this.completeJSON(instance, request, await snapshot);
      }
      catch { return this.completeFailure(instance, request, 'FS_ERR', 'cannot inspect declaration discovery'); }
    }
    if (kind === 39) {
      if (!grants.read || !grants.write) return this.deny(instance, request);
      const { staged, destination } = JSON.parse(payload);
      const result = { code: '', published: false, stagedRemoved: false };
      if (process.platform === 'win32' || [staged, destination].some(name => name.startsWith('mem://'))) {
        result.code = 'FS_UNSUPPORTED';
      } else {
        try {
          const source = filesystemPath(staged), target = filesystemPath(destination);
          if (!(await lstat(source)).isFile()) result.code = 'FS_ERR';
          else {
            // Do not race cancellation against this commit: always reconcile the
            // link/unlink outcome before completing the request.
            await link(source, target);
            result.published = true;
            await unlink(source);
            result.stagedRemoved = true;
          }
        } catch (error) {
          result.code = result.published ? 'FS_PUBLISHED'
            : ['EEXIST', 'ENOTEMPTY'].includes(error.code) ? 'FS_EXISTS'
              : ['EXDEV', 'ENOSYS', 'ENOTSUP', 'EOPNOTSUPP'].includes(error.code) ? 'FS_UNSUPPORTED' : 'FS_ERR';
        }
      }
      return this.completeJSON(instance, request, result);
    }
    if (kind === 2) {
      if (!grants.write) return this.deny(instance, request);
      try {
        await writeResource(this.resources, payload, data);
        return this.exports.kame_wasm_complete_nil(instance, request);
      } catch (error) {
        return this.completeFailure(instance, request, 'FS_ERR', `cannot write file: ${error.message}`);
      }
    }
    if (kind === 4) {
      if (!grants.env) return this.deny(instance, request);
      let value = env[payload];
      for (const entry of context.environment ?? []) {
        const at = entry.indexOf('=');
        if (at > 0 && entry.slice(0, at) === payload) value = entry.slice(at + 1);
      }
      if (value === undefined) return this.exports.kame_wasm_complete_nil(instance, request);
      const encoded = this.write(value, 'environmentValue');
      return this.exports.kame_wasm_complete_text(instance, request, encoded.pointer, encoded.length);
    }
    if (kind === 13 || kind === 14 || kind === 15 || kind === 32 || kind === 33 || kind === 34 || kind === 35 || kind === 36 || kind === 37 || kind === 38) {
      const decoded = JSON.parse(payload);
      const outputOnly = Array.isArray(decoded.kinds) && decoded.kinds.some(kind => kind === 'emit' || kind === 'callable') && decoded.kinds.every(kind => kind && kind !== 'each');
      if (!grants.run && !outputOnly) return this.deny(instance, request);
      if (decoded.terminalRequired === true) return this.completeFailure(instance, request, 'FEATURE_UNSUP', 'this host cannot hand off a controlling terminal');
      const serviceReadyProbe = kind === 15 && decoded.serviceReady === true;
      const stages = kind === 13 ? [decoded] : kind === 14 ? decoded : decoded.stages;
      const redirections = kind === 15 || kind === 32 || kind === 33 || kind === 34 || kind === 35 || kind === 36 || kind === 37 || kind === 38 ? decoded : { input: '', output: '', append: false };
      redirections.wireKind = kind;
      const graph = this.processGroups.get(`${instance}:${rawRequest}`);
      if (graph && decoded.kinds?.includes('callable')) {
        redirections.callableStages = graph.stages;
        redirections.graphReady = () => { graph.markStageReady(); graph.markReady(); };
      }
      if (decoded.stageParent !== undefined) {
        const route = decoded.stageParent;
        if (!route || !Number.isSafeInteger(route.graph) || route.graph <= 0 || !Number.isSafeInteger(route.index) || route.index < 0 ||
            ['input', 'stdout', 'stderr'].some((name) => typeof route[name] !== 'boolean') ||
            (route.input && (!Number.isSafeInteger(decoded.inputRoot) || decoded.inputRoot < 0 || decoded.inputRoot >= stages.length || decoded.inputMode === 'invocation'))) {
          return this.completeFailure(instance, request, 'EXPR_INVALID', 'invalid callable stage ports');
        }
        const parent = this.processGroups.get(`${instance}:${route.graph}`);
        if (!parent || parent === graph) return this.completeFailure(instance, request, 'HOST_FAIL', 'callable stage graph is unavailable');
        await parent.stageReady;
        const ports = parent.stages.get(route.index);
        if (!ports || ports.ended) return this.completeFailure(instance, request, 'HOST_FAIL', 'callable stage ports are unavailable');
        redirections.inheritedInput = route.input ? ports.input : undefined;
        redirections.stdoutRoute = route.stdout ? ports.stdoutRoute : undefined;
        redirections.stderrRoute = route.stderr ? ports.stderrRoute : undefined;
        redirections.signal = context.signal ? AbortSignal.any([context.signal, ports.signal]) : ports.signal;
      }
      if (redirections.capture && !this.exports.kame_wasm_complete_capture) return this.completeFailure(instance, request, 'FEATURE_UNSUP', 'host has no binary capture completion');
      // Every declared destination must be a well-formed path covered by the
      // matching grant. The helper returns the terminal result to propagate, or
      // null when the path is allowed.
      const redirectionPath = (path, capability, message) => {
        if (typeof path !== 'string' || path.includes('\0')) return { result: this.completeFailure(instance, request, 'EXPR_INVALID', message) };
        if (path && (!grants[capability] || !pathGranted(resolve(path), context[`${capability}Roots`]))) return { result: this.deny(instance, request) };
        return null;
      };
      for (const [field, capability] of [['input', 'read'], ['output', 'write']]) {
        const name = redirectionPath(redirections[field], capability, 'invalid redirection path');
        if (name) return name.result;
        for (const setup of redirections.setup ?? []) {
          const path = redirectionPath(setup[field] ?? '', capability, 'invalid stage redirection path');
          if (path) return path.result;
          // A stage stderr route is always a write, whether it names a file or
          // duplicates the stage's stdout destination.
          if (field !== 'output') continue;
          const errorPath = redirectionPath(setup.error ?? '', 'write', 'invalid stage redirection path');
          if (errorPath) return errorPath.result;
        }
      }
      if (context.runRoots !== null && context.runRoots !== undefined) {
        for (const args of stages) {
          if (args.length === 0) continue; // Native operators have no executable.
          if (!args[0].includes('/')) return this.deny(instance, request);
          const executable = resolve(args[0]);
          if (!context.runRoots.some((root) => executable === root || executable.startsWith(`${root}/`))) return this.deny(instance, request);
        }
      }
      const detached = context.concurrent === true;
      redirections.streamItem = (node, chunk) => {
        if (!this.exports.kame_wasm_stream_item) return -124;
        const pointer = this.scratch('streamItem', chunk.length || 1);
        new Uint8Array(this.exports.memory.buffer, pointer, chunk.length).set(chunk);
        return this.exports.kame_wasm_stream_item(instance, request, node, pointer, chunk.length);
      };
      const onSnapshot = this.exports.kame_wasm_process_snapshot && [32, 33, 34, 35, 36, 37, 38].includes(kind) ? (value) => {
        const data = new TextEncoder().encode(JSON.stringify(value));
        if (data.length > 1048576) return; // Progress is optional, never fail a large graph for inspection.
        const pointer = this.scratch('processSnapshot', data.length || 1);
        new Uint8Array(this.exports.memory.buffer, pointer, data.length).set(data);
        const status = this.exports.kame_wasm_process_snapshot(instance, request, pointer, data.length);
        if (status === 0) this.drainEvents(instance, context);
      } : null;
      const completion = await runArgvCapture(stages, { ...context, ...redirections, onSnapshot, discardStdout: serviceReadyProbe, onStarted: () => { this.processStarted(instance, detached ? request : undefined); return this.startedProcessGroup(instance, context, rawRequest); }, onStdout: redirections.stream ? (chunk) => { this.processStream(instance, false, chunk, detached ? request : undefined); this.drainEvents(instance, context); } : null, onStderr: serviceReadyProbe ? () => {} : context.streaming ? (chunk) => { this.processStream(instance, true, chunk, detached ? request : undefined); this.drainEvents(instance, context); } : null });
      if (completion.ok) {
        if (redirections.capture) {
          const { stdout, stderr, ...metadata } = completion.value;
          const data = this.write(JSON.stringify(metadata), 'captureMetadata');
          const output = this.write(stdout ?? Buffer.alloc(0), 'captureOutput');
          const error = this.write(stderr ?? Buffer.alloc(0), 'captureError');
          return this.exports.kame_wasm_complete_capture(instance, request, data.pointer, data.length, output.pointer, output.length, error.pointer, error.length);
        }
        if ((kind === 13 || kind === 14) && completion.value.status === 0 && completion.value.signal === 0) {
          const encoded = this.write(completion.value.stdout, 'captureStdout');
          const status = this.exports.kame_wasm_complete_text(instance, request, encoded.pointer, encoded.length);
          if (status !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
          this.drainEvents(instance, context);
          return status;
        }
        return this.completeJSON(instance, request, completion.value);
      }
      return this.completeFailure(instance, request, completion.code, completion.message);
    }
    if (kind === 21) {
      let recipe;
      try { recipe = JSON.parse(payload); } catch { return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid output preparation request'); }
      if (!Array.isArray(recipe.outputs) || recipe.outputs.some((name) => typeof name !== 'string' || name.includes('\0'))) return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid recipe outputs');
      try { for (const name of recipe.outputs) await mkdir(dirname(name), { recursive: true }); }
      catch { return this.completeFailure(instance, request, 'FS_ERR', 'cannot create output directory'); }
      return this.exports.kame_wasm_complete_nil(instance, request);
    }
    if (kind === 3 || kind === 16) {
      if (!grants.run) return this.deny(instance, request);
      if (kind === 16) {
        let recipe;
        try { recipe = JSON.parse(payload); } catch { return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid recipe request'); }
        if (typeof recipe.script !== 'string' || !Array.isArray(recipe.outputs) || recipe.outputs.some((name) => typeof name !== 'string' || name.includes('\0'))) return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid recipe outputs');
        try { for (const name of recipe.outputs) await mkdir(dirname(name), { recursive: true }); }
        catch { return this.completeFailure(instance, request, 'FS_ERR', 'cannot create output directory'); }
        payload = recipe.script;
        if (recipe.cwd !== undefined) {
          if (typeof recipe.cwd !== 'string' || recipe.cwd.includes('\0') || !isAbsolute(recipe.cwd)) return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid recipe cwd');
          context = { ...context, cwd: recipe.cwd };
        }
        if (recipe.shell !== undefined) {
          if (!Array.isArray(recipe.shell) || recipe.shell.length === 0 || recipe.shell.some((argument) => typeof argument !== 'string' || argument.includes('\0')) || recipe.shell[0] === '') return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid recipe shell argv');
          const defaultPosixShell = recipe.shell.length === 2 && recipe.shell[0] === '/bin/sh' && recipe.shell[1] === '-c';
          const shell = defaultPosixShell ? context.shell.length !== 0 ? context.shell : defaultShell() : recipe.shell;
          context = { ...context, shell };
        }
        if (recipe.environment !== undefined) {
          if (!Array.isArray(recipe.environment) || recipe.environment.some((entry) => typeof entry !== 'string' || entry.includes('\0') || entry.indexOf('=') < 1)) return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid recipe environment');
          context = { ...context, environment: recipe.environment, environmentExact: true };
        }
      }
      if (context.streaming) {
        const detached = context.concurrent === true;
        await runProcess(this, instance, payload, context, detached ? request : undefined, rawRequest);
        return 0;
      }
      const completion = await runProcessDirect(payload, context);
      if (completion.ok) {
        const encoded = this.write(completion.text, 'processText');
        return this.exports.kame_wasm_complete_text(instance, request, encoded.pointer, encoded.length);
      }
      return this.completeFailure(instance, request, completion.code, completion.message);
    }
    if (kind === 8) {
      return this.completeInt(instance, request, BigInt(Date.now()) * 1000000n);
    }
    if (kind === 9) {
      return this.completeInt(instance, request, process.hrtime.bigint());
    }
    if (kind === 10) {
      let bytes;
      try {
        bytes = readFileSync(cacheEntryPath(key));
      } catch {
        return this.exports.kame_wasm_complete_nil(instance, request);
      }
      const pointer = this.scratch('cacheRead', bytes.length || 1);
      new Uint8Array(this.exports.memory.buffer, pointer, bytes.length).set(bytes);
      return this.exports.kame_wasm_complete_bytes(instance, request, pointer, bytes.length);
    }
    if (kind === 11) {
      const owner = this.cacheLeaseKey(instance, key);
      const writing = (async () => {
        const path = cacheEntryPath(key);
        await writeFileAtomic(path, record, true);
        pruneCacheDirectory(dirname(path));
      })();
      this.cacheWrites.set(owner, writing);
      try {
        await writing;
      } catch (error) {
        return this.completeFailure(instance, request, 'FS_ERR', `cannot write cache record: ${error.message}`);
      } finally {
        if (this.cacheWrites.get(owner) === writing) this.cacheWrites.delete(owner);
      }
      return this.exports.kame_wasm_complete_nil(instance, request);
    }
    if (kind === 12) {
      // A completed producer may leave its record write queued without a
      // completion. Await that write so invalidation cannot overtake it.
      const writing = this.cacheWrites.get(this.cacheLeaseKey(instance, key));
      if (writing) await writing.catch(() => {});
      try {
        rmSync(cacheEntryPath(key), { force: true });
      } catch (error) {
        return this.completeFailure(instance, request, 'FS_ERR', `cannot delete cache record: ${error.message}`);
      }
      return this.exports.kame_wasm_complete_nil(instance, request);
    }
    return this.completeFailure(instance, request, 'FEATURE_UNSUP', `host request kind ${kind} is not implemented in this stage`);
  }

  registerPlugins(instance, context) {
    const declarations = context.plugins ?? [];
    if (!Array.isArray(declarations) || declarations.length === 0) return;
    let encoded;
    try { encoded = JSON.stringify(declarations); }
    catch { throw Object.assign(new Error('plugin declarations must be JSON serializable'), { code: 'PLUGIN_CONFIG' }); }
    const bytes = this.write(encoded, 'publishResult');
    if (this.exports.kame_wasm_register_plugins(instance, bytes.pointer, bytes.length) !== 0) throw this.compileFailure(instance, 'PLUGIN_CONFIG');
  }

  async pluginCallback(instance, request, payload, context) {
    if (typeof payload === 'string') {
      try { payload = JSON.parse(payload); }
      catch { return this.completeFailure(instance, request, 'PLUGIN_PROTOCOL', 'invalid plugin request'); }
    }
    const identityFields = ['plugin', 'pluginVersion', 'operation', 'operationVersion'];
    if (!payload || typeof payload !== 'object' || identityFields.some((field) => typeof payload[field] !== 'string') || !Number.isSafeInteger(payload.generation) || !Number.isSafeInteger(payload.attempt) || !Array.isArray(payload.argsJSON)) {
      return this.completeFailure(instance, request, 'PLUGIN_PROTOCOL', 'invalid plugin request');
    }
    const callbacks = context.pluginCallbacks;
    const callback = callbacks instanceof Map ? callbacks.get(payload.plugin) : callbacks?.[payload.plugin];
    const declaration = context.plugins.find((plugin) => plugin?.name === payload.plugin);
    const executable = declaration?.argv;
    if (typeof callback !== 'function' && (!Array.isArray(executable) || executable.length === 0 || executable.some((part) => typeof part !== 'string' || part.length === 0))) return this.completeFailure(instance, request, 'FEATURE_UNSUP', 'plugin adapter is unavailable');
    const maxRequestBytes = payload.maxRequestBytes;
    const maxResponseBytes = payload.maxResponseBytes;
    const timeoutMS = payload.timeoutMS;
    if (![maxRequestBytes, maxResponseBytes, timeoutMS].every(Number.isSafeInteger) || maxRequestBytes < 1 || maxResponseBytes < 1 || timeoutMS < 1 || timeoutMS > 30000) {
      return this.completeFailure(instance, request, 'PLUGIN_PROTOCOL', 'invalid plugin limits');
    }
    let args;
    try {
      args = payload.argsJSON.map((item) => {
        if (typeof item !== 'string') throw new Error();
        return JSON.parse(item);
      });
    } catch { return this.completeFailure(instance, request, 'PLUGIN_PROTOCOL', 'invalid plugin arguments'); }
    const invocation = Object.freeze({
      protocol: 1,
      request: request.toString(),
      plugin: payload.plugin,
      pluginVersion: payload.pluginVersion,
      operation: payload.operation,
      operationVersion: payload.operationVersion,
      generation: payload.generation,
      attempt: payload.attempt,
      args,
    });
    if (new TextEncoder().encode(JSON.stringify(invocation)).length > maxRequestBytes) return this.completeFailure(instance, request, 'PLUGIN_LIMIT', 'plugin request exceeds its byte limit');
    if (context.signal?.aborted) return this.completeFailure(instance, request, 'EXEC_CANCELLED', 'plugin call cancelled');
    let timer;
    let abortListener;
    const nativeProcess = typeof callback !== 'function';
    const pluginController = new AbortController();
    const timeout = new Promise((resolveTimeout) => {
      timer = setTimeout(() => {
        stopReason = 'PLUGIN_TIMEOUT';
        pluginController.abort();
        if (!nativeProcess) resolveTimeout({ failure: 'PLUGIN_TIMEOUT' });
      }, timeoutMS);
    });
    let stopReason = '';
    const aborted = new Promise((resolveAbort) => {
      if (!context.signal) return;
      abortListener = () => {
        stopReason = 'EXEC_CANCELLED';
        pluginController.abort();
        if (!nativeProcess) resolveAbort({ failure: 'EXEC_CANCELLED' });
      };
      context.signal.addEventListener('abort', abortListener, { once: true });
    });
    let response;
    try {
      const invoke = typeof callback === 'function'
        ? Promise.resolve().then(() => callback(invocation, { signal: pluginController.signal }))
        : runPluginProcess(invocation, executable, maxResponseBytes, pluginController.signal, context.cwd, context.finalizing);
      response = await Promise.race([invoke, timeout, aborted]);
    }
    catch (error) {
      clearTimeout(timer);
      if (abortListener) context.signal.removeEventListener('abort', abortListener);
      pluginController.abort();
      if (stopReason === 'PLUGIN_TIMEOUT') return this.completeFailure(instance, request, 'PLUGIN_TIMEOUT', 'plugin adapter timed out');
      if (stopReason === 'EXEC_CANCELLED') return this.completeFailure(instance, request, 'EXEC_CANCELLED', 'plugin call cancelled');
      const code = error?.code === 'PLUGIN_LIMIT' || error?.code === 'PLUGIN_PROTOCOL' ? error.code : 'PLUGIN_FAIL';
      const message = code === 'PLUGIN_LIMIT' ? 'plugin result exceeds its byte limit' : code === 'PLUGIN_PROTOCOL' ? 'invalid plugin response' : 'plugin adapter failed';
      return this.completeFailure(instance, request, code, message);
    }
    clearTimeout(timer);
    if (abortListener) context.signal.removeEventListener('abort', abortListener);
    if (response?.failure === 'PLUGIN_TIMEOUT') { pluginController.abort(); return this.completeFailure(instance, request, 'PLUGIN_TIMEOUT', 'plugin callback timed out'); }
    if (response?.failure === 'EXEC_CANCELLED' || context.signal?.aborted) { pluginController.abort(); return this.completeFailure(instance, request, 'EXEC_CANCELLED', 'plugin call cancelled'); }
    pluginController.abort();
    const matches = response && response.protocol === 1 && response.request === invocation.request && response.plugin === invocation.plugin && response.pluginVersion === invocation.pluginVersion && response.operation === invocation.operation && response.operationVersion === invocation.operationVersion && response.generation === invocation.generation && response.attempt === invocation.attempt;
    if (!matches) return this.completeFailure(instance, request, 'PLUGIN_PROTOCOL', 'plugin response identity mismatch');
    const allowed = new Set(['protocol', 'request', 'plugin', 'pluginVersion', 'operation', 'operationVersion', 'generation', 'attempt', 'value', 'error']);
    if (Object.keys(response).some((field) => !allowed.has(field)) || (Object.hasOwn(response, 'value') === Object.hasOwn(response, 'error'))) return this.completeFailure(instance, request, 'PLUGIN_PROTOCOL', 'invalid plugin response fields');
    let encodedEnvelope;
    try { encodedEnvelope = JSON.stringify(response); }
    catch { return this.completeFailure(instance, request, 'PLUGIN_PROTOCOL', 'invalid plugin response'); }
    if (new TextEncoder().encode(encodedEnvelope).length > maxResponseBytes) return this.completeFailure(instance, request, 'PLUGIN_LIMIT', 'plugin result exceeds its byte limit');
    if (Object.hasOwn(response, 'error')) {
      const error = response.error;
      if (!error || typeof error !== 'object' || Array.isArray(error) || Object.keys(error).length !== 2 || Object.keys(error).some((field) => !['code', 'message'].includes(field)) || typeof error.code !== 'string' || !/^[A-Z][A-Z0-9_]{0,63}$/.test(error.code) || typeof error.message !== 'string' || new TextEncoder().encode(error.message).length > 256) return this.completeFailure(instance, request, 'PLUGIN_PROTOCOL', 'invalid plugin error response');
      return this.completeFailure(instance, request, error.code, error.message);
    }
    let encoded;
    try { encoded = JSON.stringify(response.value); }
    catch { return this.completeFailure(instance, request, 'PLUGIN_PROTOCOL', 'invalid plugin result'); }
    const bytes = new TextEncoder().encode(encoded);
    const pointer = this.scratch('pluginResult', bytes.length || 1);
    new Uint8Array(this.exports.memory.buffer, pointer, bytes.length).set(bytes);
    return this.exports.kame_wasm_complete_text(instance, request, pointer, bytes.length);
  }

  async customHostRequest(instance, request, kind, payload, data, context, key, record) {
    const commandGlob = kind === 48;
    if (commandGlob) kind = 6;
    const discovery = kind === 45 ? declarationScan(payload) : null;
    const capability = [1, 5, 6, 7, 20, 27, 30, 31, 45].includes(kind) ? 'read'
      : kind === 2 || kind === 39 ? 'write'
        : kind === 4 ? 'env'
          : kind === 3 || kind === 13 || kind === 14 || kind === 15 || kind === 16 || kind === 32 || kind === 33 || kind === 34 || kind === 35 || kind === 36 || kind === 37 || kind === 38 ? 'run' : null;
    if (capability && !context.grants[capability]) return this.deny(instance, request, capability);
    if ([1, 2, 5, 6, 7, 20, 27, 30, 31, 45].includes(kind) && typeof payload === 'string') {
      const grantKind = kind === 2 ? 'write' : 'read';
      const roots = context[`${grantKind}Roots`];
      const pathPayload = discovery?.pattern ?? payload;
      let names = [(kind === 6 || kind === 45) ? pathPayload.replace(/\\(.)/gs, '$1') : pathPayload];
      if (kind === 20) {
        try { names = JSON.parse(payload); } catch { return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid file metadata paths'); }
        if (!Array.isArray(names) || names.some((name) => typeof name !== 'string')) return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid file metadata paths');
      }
      if (roots !== null && roots !== undefined && names.some((name) => !pathGranted(resolve(context.cwd ?? process.cwd(), name), roots))) return this.deny(instance, request, grantKind);
    }
    if (capability === 'run' && context.runRoots !== null && context.runRoots !== undefined && [13, 14, 15, 32, 33, 34, 35, 36, 37, 38].includes(kind)) {
      let stages, decoded;
      try {
        decoded = JSON.parse(payload);
        stages = kind === 13 ? [decoded] : kind === 14 ? decoded : decoded.stages;
      } catch { return this.completeFailure(instance, request, 'HOST_FAIL', 'invalid process request'); }
      if (!Array.isArray(stages) || stages.some((args, i) => {
        if ((kind === 32 || kind === 33 || kind === 34 || kind === 35 || kind === 36 || kind === 37 || kind === 38) && Array.isArray(args) && args.length === 0 && ['merge', 'broadcast', 'balance', 'frame', 'encode', 'filter', 'copy'].includes(decoded.kinds?.[i])) return false;
        return !Array.isArray(args) || typeof args[0] !== 'string' || !args[0].includes('/') || !pathGranted(resolve(context.cwd ?? process.cwd(), args[0]), context.runRoots);
      })) return this.deny(instance, request, 'run');
    }
    if (context.signal?.aborted) return this.completeFailure(instance, request, 'EXEC_CANCELLED', 'invocation cancelled');
    const descriptor = Object.freeze({
      id: request,
      kind,
      payload: discovery?.pattern ?? payload,
      ...(discovery ? { kindMask: discovery.kinds } : {}),
      ...(commandGlob ? { commandGlob: true } : {}),
      data: data?.slice() ?? new Uint8Array(0),
      key: key?.slice() ?? null,
      record: record?.slice() ?? null,
      capability,
      signal: context.signal,
    });
    let abortListener;
    const aborted = new Promise((resolveAbort) => {
      if (!context.signal) return;
      abortListener = () => resolveAbort({ type: 'failure', code: 'EXEC_CANCELLED', message: 'invocation cancelled' });
      context.signal.addEventListener('abort', abortListener, { once: true });
    });
    let result;
    try {
      const work = Promise.resolve().then(() => context.hostRequest(descriptor));
      // With an armed finalizer, settling the callback is its acknowledgement
      // that host work has stopped. Racing abort would let cleanup touch a
      // resource while an abandoned callback still uses it.
      result = await (context.signal && !context.finalizationActive && kind !== 39 ? Promise.race([work, aborted]) : work);
    } catch (error) {
      return this.completeFailure(instance, request, error.code ?? 'HOST_FAIL', error.message ?? 'host request failed');
    } finally {
      if (abortListener) context.signal.removeEventListener('abort', abortListener);
    }
    if (context.signal?.aborted && kind !== 39) return this.completeFailure(instance, request, 'EXEC_CANCELLED', 'invocation cancelled');
    if (!result || typeof result !== 'object') return this.completeFailure(instance, request, 'HOST_FAIL', 'host callback returned no completion');
    if (result.type === 'bytes' && (result.value instanceof Uint8Array || Buffer.isBuffer(result.value))) {
      const bytes = this.write(result.value, 'customBytes');
      return this.exports.kame_wasm_complete_bytes(instance, request, bytes.pointer, bytes.length);
    }
    if (result.type === 'text' && typeof result.value === 'string') {
      const bytes = this.write(result.value, 'customText');
      return this.exports.kame_wasm_complete_text(instance, request, bytes.pointer, bytes.length);
    }
    if (result.type === 'json') return this.completeJSON(instance, request, result.value);
    if (result.type === 'nil') return this.exports.kame_wasm_complete_nil(instance, request);
    if (result.type === 'failure' && typeof result.code === 'string' && typeof result.message === 'string') {
      return this.completeFailure(instance, request, result.code, result.message);
    }
    return this.completeFailure(instance, request, 'HOST_FAIL', 'host callback returned an invalid completion');
  }

  cacheLeaseKey(instance, key) {
    return `${instance}:${Buffer.from(key).toString('hex')}`;
  }

  async releaseCacheLease(instance, key) {
    const owner = this.cacheLeaseKey(instance, key);
    await this.releaseCacheOwner(owner);
  }

  async releaseCacheOwner(owner) {
    const writing = this.cacheWrites.get(owner);
    if (writing) { try { await writing; } catch {} }
    const acquired = this.cacheLeases.get(owner);
    if (!acquired) return;
    this.cacheLeases.delete(owner);
    let release;
    try { release = await acquired; } catch { return; }
    await release();
  }

  step(instance, context) {
    const cancelling = context?.signal?.aborted === true;
    const finalizing = this.exports.kame_wasm_finalization_tick?.(instance, process.hrtime.bigint(), cancelling ? 1 : 0);
    if (cancelling && finalizing !== 1) throw Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' });
    let work;
    if (context?.api !== true && context?.human === true && liveDashboard()) {
      const bytes = this.copyQuery((handle, dst, capacity, length) => this.exports.kame_wasm_work_prepare(handle, dst, capacity, length), instance);
      if (bytes.length) {
        work = JSON.parse(this.decode0(bytes));
        observeCLIEvent(work, instance);
        // A synchronous evaluator may not return in time for an animation tick.
        dashboardLast = -Infinity;
        redrawDashboard();
      }
    }
    try { return this.exports.kame_wasm_step(instance); }
    finally { if (work) observeCLIEvent({ ...work, type: 'work-finished' }, instance); }
  }

  async waitReady(instance, context) {
    this.exports.kame_wasm_finalization_tick?.(instance, process.hrtime.bigint(), 0);
    const remaining = Number(this.exports.kame_wasm_finalization_budget?.(instance, 1) ?? 0n);
    if (remaining < 0) return;
    if (remaining === 0) return waitOutputReady(context.signal);
    const deadline = new AbortController();
    const abort = () => deadline.abort();
    context.signal?.addEventListener('abort', abort, { once: true });
    if (context.signal?.aborted) abort();
    const timer = setTimeout(abort, remaining);
    try { await waitOutputReady(deadline.signal); }
    finally { clearTimeout(timer); context.signal?.removeEventListener('abort', abort); }
  }

  async cleanupInstance(instance, context) {
    if (context && this.exports.kame_wasm_finalization_tick) {
      const pending = new Set();
      const stopping = { ...context, concurrent: true, signal: AbortSignal.abort() };
      while (this.exports.kame_wasm_finalization_tick(instance, process.hrtime.bigint(), 1) === 1) {
        const state = this.step(instance);
        this.drainEvents(instance, stopping);
        this.drainExpressionEffects(instance);
        if (state === 1) {
          const work = this.service(instance, stopping).finally(() => pending.delete(work));
          pending.add(work);
        } else {
          await Promise.race([...pending, new Promise(resolve => setTimeout(resolve, 5))]);
        }
      }
      await Promise.all(pending);
      this.drainEvents(instance, stopping);
      this.drainExpressionEffects(instance);
    }
    const prefix = `${instance}:`;
    for (const owner of this.recordReaders?.keys() ?? []) if (owner.startsWith(prefix)) this.closeRecordReader(owner);
    await Promise.all([...this.cacheWrites].filter(([owner]) => owner.startsWith(prefix)).map(([, writing]) => writing.catch(() => {})));
    await Promise.all([...this.cacheLeases.keys()].filter((owner) => owner.startsWith(prefix)).map((owner) => this.releaseCacheOwner(owner)));
    for (const owner of this.processGroups.keys()) if (owner.startsWith(prefix)) this.processGroups.delete(owner);
    return this.resultDiagnostic(instance);
  }

  closeRecordReader(owner) {
    const cursor = this.recordReaders?.get(owner);
    if (cursor) {
      cursor.closed = true;
      this.recordReaders.delete(owner);
      if (cursor.stdin && this.stdinRecordReaders?.get(cursor.inputFD) === owner) this.stdinRecordReaders.delete(cursor.inputFD);
      if (cursor.owned !== false) closeSync(cursor.fd);
    }
  }

  openStdinRecord(inputFD, delimiter, owner) {
    const stats = fstatSync(inputFD);
    let fd = inputFD, owned = false, eof = false;
    if (stats.isFIFO() && process.platform === 'linux') {
      // Opening procfs creates an independent nonblocking file description for
      // the same pipe. dup() would change the caller's shared status flags.
      try { fd = openSync(`/proc/self/fd/${inputFD}`, fsConstants.O_RDONLY | fsConstants.O_NONBLOCK); owned = true; }
      catch { throw Object.assign(new Error('cannot create a cancellation-safe pipe reader'), { code: 'FEATURE_UNSUP' }); }
    } else if (!stats.isFile()) {
      try { eof = stats.isCharacterDevice() && process.platform === 'linux' && realpathSync(`/proc/self/fd/${inputFD}`) === '/dev/null'; } catch {}
      if (!eof) throw Object.assign(new Error('this Node stdin handle has no cancellation-safe reader (sockets and non-Linux pipes are unsupported)'), { code: 'FEATURE_UNSUP' });
    }
    this.stdinRecordReaders ??= new Map();
    this.stdinRecordReaders.set(inputFD, owner);
    return { fd, owned, eof, name: '', stdin: true, inputFD, delimiter, buffer: Buffer.alloc(65537), size: 0, closed: false };
  }

  async readStdinRecord(cursor, context) {
    const deadline = context.timeoutMS > 0 ? performance.now() + context.timeoutMS : Infinity;
    // ponytail: single-byte reads preserve every byte after a delimiter. A
    // bounded peek transport can replace this if throughput becomes a problem.
    for (;;) {
      await new Promise((resolve) => setImmediate(resolve));
      if (cursor.closed || context.signal?.aborted) throw Object.assign(new Error('record input cancelled'), { code: 'EXEC_CANCELLED' });
      if (performance.now() >= deadline) throw Object.assign(new Error('record input timed out'), { code: 'RECIPE_TIMEOUT' });
      if (cursor.eof) return 0;
      for (let i = 0; i < 4096; i++) {
        let count;
        try { count = readSync(cursor.fd, cursor.buffer, cursor.size, 1, null); }
        catch (error) {
          if (!['EAGAIN', 'EWOULDBLOCK', 'EINTR'].includes(error.code)) throw error;
          await new Promise((resolve) => setTimeout(resolve, 1));
          break;
        }
        if (count === 0) { cursor.eof = true; const size = cursor.size; cursor.size = 0; return size; }
        const byte = cursor.buffer[cursor.size++];
        if (cursor.size > 65536) throw Object.assign(new Error('record exceeds 64 KiB'), { code: 'KASH_RECORD_LIMIT' });
        if (byte === cursor.delimiter) { const size = cursor.size; cursor.size = 0; return size; }
      }
    }
  }

  resultDiagnostic(instance) {
    if (!this.exports.kame_wasm_result_diagnostic) return undefined;
    try {
      const bytes = this.copyQuery((handle, dst, capacity, length) => this.exports.kame_wasm_result_diagnostic(handle, dst, capacity, length), instance);
      return bytes.length ? JSON.parse(this.decode0(bytes)).diagnostic : undefined;
    } catch (error) {
      // Fatal allocator exhaustion may prevent diagnostic copying; it must not
      // replace an already established invocation failure or prevent disposal.
      if (error.code === 'NO_MEMORY') return undefined;
      throw error;
    }
  }

  startedProcessGroup(instance, context, rawRequest) {
    this.drainEvents(instance, context);
    if (rawRequest === undefined) return undefined;
    return this.processGroups.get(`${instance}:${rawRequest}`);
  }

  deny(instance, request, capability) {
    const message = capability === 'read' ? 'read access denied; grant the required path with --allow-read=ROOT' : 'operation capability denied';
    return this.completeFailure(instance, request, 'CAP_DENIED', message);
  }

  async evaluate(source, expression, context, name) {
    if (context.signal?.aborted) throw Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' });
    const instance = this.exports.kame_wasm_instance_create();
    if (instance === 0n) throw Object.assign(new Error('cannot create WASM instance'), { code: 'NO_MEMORY' });
    let failure, primaryDiagnostic;
    try {
      this.compileBuild(instance, source, name, context);
      this.registerPlugins(instance, context);
      this.inspectionGrant(instance, '', '');
      for (const grant of context.portableGrants ?? []) {
        if (grant.names.length === 0) this.inspectionGrant(instance, grant.capability, '');
        else for (const name of grant.names) this.inspectionGrant(instance, grant.capability, name);
      }
      if (context.cwd) {
        const directory = this.write(context.cwd, 'expressionDirectory');
        if (this.exports.kame_wasm_set_directory(instance, directory.pointer, directory.length) !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
      }
      const encoded = this.write(expression, 'expression');
      if (Array.isArray(source) && this.exports.kame_wasm_set_forwarding(instance, 1) !== 0) throw this.compileFailure(instance, 'HOST_FAIL');
      const start = () => this.exports.kame_wasm_expression_begin(instance, encoded.pointer, encoded.length);
      if (await this.registerDeclarations(instance, context, start) !== 0) throw this.compileFailure(instance, 'PARSE_ERR');
      if (!context.captureLimit) this.recordCaptureLimit(instance, context);
      for (;;) {
        await this.waitReady(instance, context);
        if (context.signal?.aborted) {
          throw Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' });
        }
        const state = this.step(instance, context);
        this.drainExpressionEffects(instance);
        if (state === 2) break;
        if (state !== 1) continue;
        await this.service(instance, context);
      }
      return this.copyResult(instance);
    } catch (error) {
      failure = error;
      primaryDiagnostic = lastDiagnostic;
      throw error;
    } finally {
      try {
        if (context.signal?.aborted) this.exports.kame_wasm_expression_cancel(instance);
        const diagnostic = await this.cleanupInstance(instance, context);
        if (failure && diagnostic) failure.diagnostics = [diagnostic];
      } finally {
        this.exports.kame_wasm_instance_free(instance);
        if (failure) lastDiagnostic = primaryDiagnostic;
      }
    }
  }

  drainExpressionEffects(instance) {
    for (;;) {
      const kind = this.exports.kame_wasm_expression_effect_kind(instance);
      if (kind === 0) return;
      const length = this.exports.kame_wasm_expression_effect_length(instance);
      const pointer = this.scratch('result', length || 1);
      if (this.exports.kame_wasm_expression_effect_copy(instance, pointer, length) !== 0) throw new Error('expression effect copy failed');
      const data = new Uint8Array(this.exports.memory.buffer, pointer, length).slice();
      if (kind === 2) stderr.write(data); else stdout.write(data);
    }
  }

  async parse(lang, name, text) {
    const instance = this.exports.kame_wasm_instance_create();
    if (instance === 0n) throw Object.assign(new Error('cannot create WASM instance'), { code: 'NO_MEMORY' });
    try {
      const langBytes = this.write(lang, 'parseLang');
      const nameBytes = this.write(name, 'parseName');
      const textBytes = this.write(text, 'parseText');
      const call = (handle, dst, dstLen, lengthPointer) => this.exports.kame_wasm_parse(handle, langBytes.pointer, langBytes.length, nameBytes.pointer, nameBytes.length, textBytes.pointer, textBytes.length, dst, dstLen, lengthPointer);
      return this.copyQuery(call, instance);
    } finally {
      this.exports.kame_wasm_instance_free(instance);
    }
  }

  async format(lang, name, text, indentStyle, indentWidth) {
    const instance = this.exports.kame_wasm_instance_create();
    if (instance === 0n) throw Object.assign(new Error('cannot create WASM instance'), { code: 'NO_MEMORY' });
    try {
      const langBytes = this.write(lang, 'formatLang');
      const nameBytes = this.write(name, 'formatName');
      const textBytes = this.write(text, 'formatText');
      const indentBytes = this.write(indentStyle, 'formatIndent');
      const call = (handle, dst, dstLen, lengthPointer) => this.exports.kame_wasm_format(handle, langBytes.pointer, langBytes.length, nameBytes.pointer, nameBytes.length, textBytes.pointer, textBytes.length, indentBytes.pointer, indentBytes.length, indentWidth, dst, dstLen, lengthPointer);
      return this.copyQuery(call, instance);
    } finally {
      this.exports.kame_wasm_instance_free(instance);
    }
  }

  async prepared(source, run, name, context, resolveTools = true) {
    const instance = this.exports.kame_wasm_instance_create();
    if (instance === 0n) throw Object.assign(new Error('cannot create WASM instance'), { code: 'NO_MEMORY' });
    try {
      this.compileBuild(instance, source, name, context);
      if (context) {
        const directory = this.write(context.cwd ?? process.cwd(), 'inspectionDirectory');
        if (this.exports.kame_wasm_set_directory(instance, directory.pointer, directory.length) !== 0 || this.exports.kame_wasm_set_forwarding(instance, 1) !== 0) throw Object.assign(new Error('inspection host forwarding unavailable'), { code: 'HOST_FAIL' });
        this.inspectionGrant(instance, '', '');
        for (const grant of context.portableGrants ?? []) {
          if (grant.names.length === 0) this.inspectionGrant(instance, grant.capability, '');
          else for (const name of grant.names) this.inspectionGrant(instance, grant.capability, name);
        }
      }
      if (await this.registerDeclarations(instance, context, () => this.exports.kame_wasm_prepare(instance)) !== 0) throw this.compileFailure(instance, 'PARSE_ERR');
      if (context) this.recordCaptureLimit(instance, context);
      if (resolveTools) {
        const names = JSON.parse(this.decode0(this.copyQuery((handle, dst, capacity, length) => this.exports.kame_wasm_tools(handle, dst, capacity, length), instance)));
        for (const tool of names) this.setToolPath(instance, tool, resolveTool(tool, Array.isArray(source) ? source.toolOverrides : [], context?.toolCache));
      }
      if (context) return await this.copyInspectionQuery(run(instance), instance, context);
      return this.copyQuery(run(instance), instance);
    } finally {
      this.exports.kame_wasm_instance_free(instance);
    }
  }

  async registerDeclarations(instance, context, start) {
    for (;;) {
      const status = start();
      if (status !== 6) {
        if (context?.declarationState) {
          const resources = this.copyQuery((handle, dst, capacity, length) =>
            this.exports.kame_wasm_declaration_state(handle, dst, capacity, length), instance);
          context.declarationState(JSON.parse(this.decode0(resources)), status === 0);
        }
        return status;
      }
      if (!context || this.exports.kame_wasm_step(instance) !== 1 || await this.service(instance, { ...context, registeringDeclarations: true }) !== 0) {
        throw Object.assign(new Error('declaration host request could not be serviced'), { code: 'HOST_FAIL' });
      }
    }
  }

  compileBuild(instance, source, name, context = {}) {
    this.applyBuildSourceContext(source, context);
    if (name) this.setSourceName(instance, name);
    const compiled = this.write(Array.isArray(source) ? '' : source, 'buildSource');
    if (this.exports.kame_wasm_source_compile(instance, compiled.pointer, compiled.length) !== 0) throw this.compileFailure(instance, 'PARSE_ERR');
    if (Array.isArray(source)) this.setBuildSources(instance, source, context);
    this.recordCaptureLimit(instance, context);
  }

  applyBuildSourceContext(source, context) {
    if (Array.isArray(source) && source.declarationScans) {
      context.declarationScans = source.declarationScans;
      context.declarationSources = source.declarationSources;
    }
  }

  setBuildSources(instance, source, context) {
    if (!this.exports.kame_wasm_set_build_sources) throw Object.assign(new Error('include source ABI unavailable'), { code: 'FEATURE_UNSUP' });
    const descriptor = this.write(JSON.stringify({ sources: source, compositionDiscoveries: source.compositionDiscoveries, defines: source.defines, parameters: source.parameters, environment: source.environment ?? context.environment, toolOverrides: source.toolOverrides, force: source.force, trackTimings: context.api === true ? 0 : 1, jobs: context.jobs ?? 1, timeoutMS: context.timeoutMS ?? 0, retryCount: context.retryCount ?? 0, retainBytes: context.logLimit ?? 0, captureLimit: context.captureLimit ?? 0 }), 'buildDescriptor');
    if (this.exports.kame_wasm_set_build_sources(instance, descriptor.pointer, descriptor.length) !== 0) throw this.compileFailure(instance, 'PARSE_ERR');
  }

  recordCaptureLimit(instance, context) {
    const limit = this.exports.kame_wasm_capture_limit?.(instance) ?? 0;
    if (limit > 0 && context) context.captureLimit = limit;
  }

  setSourceName(instance, name) {
    const bytes = this.write(name, 'sourceName');
    if (this.exports.kame_wasm_set_source_name(instance, bytes.pointer, bytes.length) !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
  }

  async targetOperands(source, targets, name, context) {
    const bytes = await this.prepared(source, () => {
      const operands = this.write(JSON.stringify(targets), 'operands');
      return (handle, dst, capacity, length) => this.exports.kame_wasm_target_operands(handle, operands.pointer, operands.length, dst, capacity, length);
    }, name, context, false);
    return JSON.parse(this.decode0(bytes));
  }

  async planJSON(source, target, expand, name, context) {
    return this.prepared(source, (instance) => {
      const targetBytes = this.write(target, 'inputTarget');
      const flag = expand ? 1 : 0;
      return (handle, dst, dstLen, lengthPointer) => this.exports.kame_wasm_plan(handle, targetBytes.pointer, targetBytes.length, flag, dst, dstLen, lengthPointer);
    }, name, context);
  }

  async graphJSON(source, target, depth, kind, queryOption, name, context) {
    return this.prepared(source, (instance) => {
      const targetBytes = this.write(target, 'outputTarget');
      // The legacy ABI slot expands span queries or selects affected plans.
      const flag = queryOption ? 1 : 0;
      return (handle, dst, dstLen, lengthPointer) => this.exports.kame_wasm_graph(handle, targetBytes.pointer, targetBytes.length, depth, kind, flag, dst, dstLen, lengthPointer);
    }, name, context, kind !== graphKinds.list);
  }

  async toolNames(source, name, context) {
    const bytes = await this.prepared(source, () => {
      return (handle, dst, dstLen, lengthPointer) => this.exports.kame_wasm_tools(handle, dst, dstLen, lengthPointer);
    }, name, context, false);
    return JSON.parse(this.decode0(bytes));
  }

  setToolPath(instance, name, path) {
    const n = this.write(name, 'toolName');
    const p = this.write(path, 'toolPath');
    if (this.exports.kame_wasm_set_tool_path(instance, n.pointer, n.length, p.pointer, p.length) !== 0) throw new Error('cannot supply tool path');
  }

  inspectionGrant(instance, capability, name) {
    const c = this.write(capability, 'grantCapability');
    const n = this.write(name, 'grantName');
    if (this.exports.kame_wasm_inspection_grant(instance, c.pointer, c.length, n.pointer, n.length) !== 0) throw Object.assign(new Error('inspection capability policy unavailable'), { code: 'HOST_FAIL' });
  }

  async toolsCheck(source, target, name, context) {
    return this.prepared(source, (instance) => {
      const t = this.write(target, 'planTarget');
      const query = context?.cliReport ? this.exports.kame_wasm_tools_check_report : this.exports.kame_wasm_tools_check;
      if (!query) throw Object.assign(new Error('tool-check presentation query unavailable'), { code: 'FEATURE_UNSUP' });
      return (handle, dst, dstLen, lengthPointer) => query(handle, t.pointer, t.length, dst, dstLen, lengthPointer);
    }, name, context);
  }

  // drainEvents pops every queued target event. JSON mode writes the raw event
  // lines to stdout; a human primary run forwards process streams and progress
  // to stdout/stderr like the native CLI.
  drainEvents(instance, context) {
    const json = context.json === true;
    const human = context.human === true && !json;
    for (;;) {
      const lengthPointer = this.scratch('eventLength', 4, 4);
      const query = this.exports.kame_wasm_target_event(instance, 0, 0, lengthPointer);
      if (query !== 0 && query !== 3) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
      const length = new DataView(this.exports.memory.buffer, lengthPointer, 4).getUint32(0, true);
      if (length === 0) { if (context.api !== true) redrawDashboard(); return; }
      const output = this.scratch('eventOutput', length || 1);
      if (this.exports.kame_wasm_target_event(instance, output, length, lengthPointer) !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
      const bytes = new Uint8Array(this.exports.memory.buffer, output, length).slice();
      for (const line of this.decode0(bytes).trim().split('\n')) {
        const event = JSON.parse(line);
        if (context.render && event.type === 'target-value') {
          context.renderData = Buffer.from(event.value?.data ?? '', event.value?.encoding === 'base64' ? 'base64' : 'utf8');
        }
        if (event.diagnostic && (event.type === 'target-failed' || event.type === 'target-cancelled')) lastDiagnostic = event.diagnostic;
        // Non-JSON expression roots only transport the rich failure; they do not
        // add build lifecycle output or count toward build summaries.
        if (!json && context.api !== true && event.resource?.kind === 'definition') continue;
        if (context.api !== true && (json || human)) observeCLIEvent(event, instance);
        if (context.events) {
          const previous = event.type === 'process-snapshot' ? context.events.findIndex((old) => old.type === event.type && old.request === event.request) : -1;
          if (previous >= 0) context.events[previous] = event;
          else context.events.push(event);
        }
      }
      if (context.api === true) {
        continue;
      } else if (json) {
        if (!context.render || !['target-value', 'target-completed'].includes(JSON.parse(this.decode0(bytes)).type)) stdout.write(bytes);
      } else if (human) {
        humanEvent(bytes, instance);
      }
    }
  }

  processStarted(instance, request) {
    const status = request === undefined ? this.exports.kame_wasm_process_started(instance) : this.exports.kame_wasm_process_started_request(instance, request);
    if (status !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
  }

  processExited(instance, request) {
    if (request === undefined) return;
    const status = this.exports.kame_wasm_process_exited_request(instance, request);
    if (status !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
  }

  processStream(instance, stderrStream, chunk, request) {
    const pointer = this.scratch('processStream', chunk.length || 1);
    new Uint8Array(this.exports.memory.buffer, pointer, chunk.length).set(chunk);
    const status = request === undefined
      ? this.exports.kame_wasm_process_stream(instance, stderrStream ? 1 : 0, pointer, chunk.length)
      : this.exports.kame_wasm_process_stream_request(instance, request, stderrStream ? 1 : 0, pointer, chunk.length);
    if (status !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
  }

  processTerminal(instance, outcome, status, signal, stdoutBytes, stderrBytes, code, message, request) {
    if (request !== undefined && this.exports.kame_wasm_request_attach(instance, request) !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
    const stdout = this.write(stdoutBytes ?? new Uint8Array(0), 'processStdout');
    const stderr = this.write(stderrBytes ?? new Uint8Array(0), 'processStderr');
    const codeBytes = this.write(code, 'processCode');
    const messageBytes = this.write(message, 'processMessage');
    if (this.exports.kame_wasm_process_terminal(instance, status, signal, outcome, stdout.pointer, stdout.length, stderr.pointer, stderr.length, codeBytes.pointer, codeBytes.length, messageBytes.pointer, messageBytes.length) !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
  }

  async materialize(source, target, context, name) {
    const instance = this.exports.kame_wasm_instance_create();
    if (instance === 0n) throw Object.assign(new Error('cannot create WASM instance'), { code: 'NO_MEMORY' });
    const pending = new Set();
    let disposed;
    const disposal = new Promise(resolve => { disposed = resolve; });
    invocationDisposals.add(disposal);
    const cancellation = new AbortController();
    const externalSignal = context.signal;
    const cancel = () => cancellation.abort();
    externalSignal?.addEventListener('abort', cancel, { once: true });
    invocationCancellations.add(cancellation);
    if (externalSignal?.aborted) cancel();
    context.concurrent = true;
    context.signal = cancellation.signal;
    let hostError, primaryDiagnostic;
    let targetStarted = false;
    let failure;
    try {
      this.compileBuild(instance, source, name, context);
      this.registerPlugins(instance, context);
      const directoryBytes = this.write(context.cwd ?? process.cwd(), 'buildDirectory');
      if (this.exports.kame_wasm_set_directory(instance, directoryBytes.pointer, directoryBytes.length) !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
      if (this.exports.kame_wasm_set_forwarding(instance, 1) !== 0) throw Object.assign(new Error('request forwarding is unavailable'), { code: 'FEATURE_UNSUP' });
      if (context.portableGrants) {
        this.inspectionGrant(instance, '', '');
        for (const grant of context.portableGrants) {
          if (grant.names.length === 0) this.inspectionGrant(instance, grant.capability, '');
          else for (const name of grant.names) this.inspectionGrant(instance, grant.capability, name);
        }
      }
      context.streaming = true;
      const encoded = this.write(target, 'buildTarget');
      if (await this.registerDeclarations(instance, context, () => this.exports.kame_wasm_target_begin(instance, encoded.pointer, encoded.length)) !== 0) throw this.compileFailure(instance, 'TGT_NO_RULE');
      this.resolveDeclaredTools(instance, source, context);
      this.recordCaptureLimit(instance, context);
      targetStarted = true;
      for (;;) {
        await this.waitReady(instance, context);
        const state = this.step(instance, context);
        this.drainEvents(instance, context);
        if (state === 2) break;
        if (state !== 1) {
          if (hostError) throw hostError;
          if (pending.size) await Promise.race([...pending, new Promise((resolve) => setTimeout(resolve, 10))]);
          continue;
        }
        if (hostError) throw hostError;
        const request = this.service(instance, context).catch((error) => { hostError = error; }).finally(() => pending.delete(request));
        pending.add(request);
        await Promise.resolve();
      }
      const kind = this.exports.kame_wasm_result_kind(instance);
      return { kind, bytes: this.copyResult(instance), events: context.events?.slice() ?? [] };
    } catch (error) {
      failure = error;
      primaryDiagnostic = lastDiagnostic;
      throw error;
    } finally {
      try {
        cancellation.abort();
        externalSignal?.removeEventListener('abort', cancel);
        await Promise.all(pending);
        try {
          if (targetStarted) this.drainEvents(instance, context);
        } finally {
          const diagnostic = await this.cleanupInstance(instance, context);
          if (context.api && failure && diagnostic) failure.diagnostics = [diagnostic];
          invocationCancellations.delete(cancellation);
          this.exports.kame_wasm_instance_free(instance);
        }
      } finally {
        if (failure) lastDiagnostic = primaryDiagnostic;
        invocationDisposals.delete(disposal);
        disposed();
      }
    }
  }

  // ponytail: reuse watch roots (1024-target limit); add a batch ABI only for larger builds.
  async materializeMany(source, targets, context, name) {
    if (context.signal?.aborted) throw Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' });
    if (targets.length === 0) return [];
    if (targets.length === 1) return [await this.materialize(source, targets[0], context, name)];
    const watch = await this.beginWatch(source, targets, name, context);
    invocationCancellations.add(watch.cancellation);
    try {
      for (;;) {
        if (context.signal.aborted) throw Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' });
        await this.waitReady(watch.instance, context);
        const state = this.drainWatch(watch);
        const snapshot = this.watchSnapshot(watch);
        this.drainEvents(watch.instance, context);
        const failed = snapshot.roots.find((root) => root.diagnosticJSON);
        if (failed) {
          const diagnostic = JSON.parse(failed.diagnosticJSON).diagnostic;
          throw Object.assign(new Error(diagnostic.message), { code: diagnostic.code, diagnostics: [diagnostic] });
        }
        if (watch.hostError) throw watch.hostError;
        if (state === 1) {
          // A completed producer may still have its accepted dependency record
          // queued. Persist it before disposal cancels outstanding host work.
          if (!snapshot.busy && this.exports.kame_wasm_next_request_kind(watch.instance) === 11) await this.service(watch.instance, context);
          else this.serviceWatchRequest(watch);
          continue;
        }
        if (!snapshot.busy) return snapshot.roots.map((root) => ({ kind: root.kind, bytes: new TextEncoder().encode(root.value ?? '') }));
        if (watch.pending.size) await Promise.race([...watch.pending, new Promise((resolve) => setTimeout(resolve, 10))]);
      }
    } finally {
      await this.disposeWatch(watch);
      invocationCancellations.delete(watch.cancellation);
    }
  }

  async beginWatch(source, targets, name, context) {
    for (const method of ['kame_wasm_watch_begin', 'kame_wasm_watch_state', 'kame_wasm_watch_invalidate', 'kame_wasm_watch_cancel_message', 'kame_wasm_watch_cancel']) {
      if (!this.exports[method]) throw Object.assign(new Error(`watch ABI is missing ${method}`), { code: 'FEATURE_UNSUP' });
    }
    const instance = this.exports.kame_wasm_instance_create();
    if (instance === 0n) throw Object.assign(new Error('cannot create WASM watch instance'), { code: 'NO_MEMORY' });
    const pending = new Set();
    const cancellation = new AbortController();
    const externalSignal = context.signal;
    const cancel = () => cancellation.abort();
    externalSignal?.addEventListener('abort', cancel, { once: true });
    context.concurrent = true;
    if (externalSignal?.aborted) cancel();
    context.signal = cancellation.signal;
    context.streaming = true;
    context.human = !context.json;
    let hostError;
    try {
      this.compileBuild(instance, source, name, context);
      this.registerPlugins(instance, context);
      const directory = this.write(context.cwd ?? process.cwd(), 'watchDirectory');
      if (this.exports.kame_wasm_set_directory(instance, directory.pointer, directory.length) !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
      if (this.exports.kame_wasm_set_forwarding(instance, 1) !== 0) throw Object.assign(new Error('request forwarding is unavailable'), { code: 'FEATURE_UNSUP' });
      if (context.portableGrants) {
        this.inspectionGrant(instance, '', '');
        for (const grant of context.portableGrants) {
          if (grant.names.length === 0) this.inspectionGrant(instance, grant.capability, '');
          else for (const name of grant.names) this.inspectionGrant(instance, grant.capability, name);
        }
      }
      const targetsBytes = this.write(JSON.stringify(targets), 'watchTargets');
      if (await this.registerDeclarations(instance, context, () => this.exports.kame_wasm_watch_begin(instance, targetsBytes.pointer, targetsBytes.length)) !== 0) throw this.compileFailure(instance, 'PARSE_ERR');
      this.resolveDeclaredTools(instance, source, context);
      this.recordCaptureLimit(instance, context);
      return { instance, pending, cancellation, context, targets, hostError, live: true, externalSignal, cancel };
    } catch (error) {
      cancellation.abort();
      externalSignal?.removeEventListener('abort', cancel);
      await Promise.all(pending);
      await this.cleanupInstance(instance, context);
      this.exports.kame_wasm_instance_free(instance);
      throw error;
    }
  }

  async reloadWatch(watch, source, targets, name, context = {}) {
    const { instance } = watch;
    if (!this.exports.kame_wasm_watch_reload_begin) throw Object.assign(new Error('watch reload ABI unavailable'), { code: 'FEATURE_UNSUP' });
    const reloadContext = { ...context, concurrent: true, streaming: true, human: !context.json, signal: watch.cancellation.signal };
    this.applyBuildSourceContext(source, reloadContext);
    if (name) this.setSourceName(instance, name);
    if (Array.isArray(source)) this.setBuildSources(instance, source, reloadContext);
    const targetsBytes = this.write(JSON.stringify(targets), 'watchTargets');
    const status = await this.registerDeclarations(instance, reloadContext, () =>
      this.exports.kame_wasm_watch_reload_begin(instance, targetsBytes.pointer, targetsBytes.length));
    if (status !== 0) throw this.compileFailure(instance, 'PARSE_ERR');
    this.resolveDeclaredTools(instance, source, reloadContext);
    this.recordCaptureLimit(instance, reloadContext);
    watch.targets = [...targets];
    return watch;
  }

  resolveDeclaredTools(instance, source, context) {
    const names = JSON.parse(this.decode0(this.copyQuery((handle, dst, capacity, length) => this.exports.kame_wasm_tools(handle, dst, capacity, length), instance)));
    for (const tool of names) this.setToolPath(instance, tool, resolveTool(tool, Array.isArray(source) ? source.toolOverrides : [], context?.toolCache));
  }

  watchSnapshot(watch) {
    const snapshot = JSON.parse(this.decode0(this.copyQuery((handle, dst, capacity, length) => this.exports.kame_wasm_watch_state(handle, dst, capacity, length), watch.instance)));
    if (watch.context.api === true) {
      const declarations = this.copyQuery((handle, dst, capacity, length) =>
        this.exports.kame_wasm_declaration_state(handle, dst, capacity, length), watch.instance);
      snapshot.declarations = JSON.parse(this.decode0(declarations));
    }
    return snapshot;
  }

  watchGlobFingerprint(watch, name, candidates) {
    const key = this.write(name, 'watchGlobKey');
    const paths = this.write(JSON.stringify(candidates), 'watchGlobCandidates');
    return this.decode0(this.copyQuery((handle, dst, capacity, length) =>
      this.exports.kame_wasm_watch_glob_fingerprint(handle, key.pointer, key.length, paths.pointer, paths.length, dst, capacity, length), watch.instance));
  }

  async declarationFingerprint(watch, record) {
    const scan = isMemoryResource(record.scan) || isFileResource(record.scan) ? record.scan : resolve(record.directory, record.scan);
    const candidates = await declarationFiles(this.resources, scan, record.kindMask);
    const instance = watch?.instance ?? this.exports.kame_wasm_instance_create();
    if (instance === 0n) throw new Error('cannot allocate declaration fingerprint instance');
    try {
      const input = this.write(JSON.stringify({ name: record.name, directory: record.directory, candidates }), 'declarationFingerprint');
      return this.decode0(this.copyQuery((handle, dst, capacity, length) =>
        this.exports.kame_wasm_declaration_fingerprint(handle, input.pointer, input.length, dst, capacity, length), instance));
    } finally {
      if (!watch) this.exports.kame_wasm_instance_free(instance);
    }
  }

  invalidateWatch(watch, resources) {
    const bytes = this.write(JSON.stringify(resources), 'invalidations');
    const status = this.exports.kame_wasm_watch_invalidate(watch.instance, bytes.pointer, bytes.length);
    if (status !== 0) throw diagnosticError(this.instanceDiagnostic(watch.instance), 'HOST_FAIL');
  }

  cancelWatchActive(watch) {
    if (!this.exports.kame_wasm_watch_cancel_active) throw Object.assign(new Error('watch cancel-active ABI unavailable'), { code: 'FEATURE_UNSUP' });
    if (this.exports.kame_wasm_watch_cancel_active(watch.instance) !== 0) throw diagnosticError(this.instanceDiagnostic(watch.instance), 'HOST_FAIL');
  }

  async restartWatch(watch, targets) {
    if (!this.exports.kame_wasm_watch_restart) throw Object.assign(new Error('watch restart ABI unavailable'), { code: 'FEATURE_UNSUP' });
    const bytes = this.write(JSON.stringify(targets), 'watchTargets');
    const status = this.exports.kame_wasm_watch_restart(watch.instance, bytes.pointer, bytes.length);
    if (status !== 0) throw this.compileFailure(watch.instance, 'PARSE_ERR');
  }

  watchCancellationMessage(watch, resources) {
    const bytes = this.write(JSON.stringify(resources), 'cancellationKeys');
    return this.decode0(this.copyQuery((handle, dst, capacity, length) => this.exports.kame_wasm_watch_cancel_message(handle, bytes.pointer, bytes.length, dst, capacity, length), watch.instance));
  }

  drainWatch(watch) {
    const { instance, context } = watch;
    const state = this.step(instance, context);
    this.drainEvents(instance, context);
    this.drainExpressionEffects(instance);
    return state;
  }

  serviceWatchRequest(watch) {
    const request = this.service(watch.instance, watch.context)
      .catch((error) => { watch.hostError = error; })
      .finally(() => watch.pending.delete(request));
    watch.pending.add(request);
  }

  async disposeWatch(watch) {
    if (!watch?.live) return;
    watch.live = false;
    if (this.exports.kame_wasm_watch_shutdown && this.exports.kame_wasm_watch_shutdown(watch.instance) === 0) {
      const context = { ...watch.context, concurrent: true, streaming: true, signal: new AbortController().signal };
      const prefix = `${watch.instance}:`;
      const deadline = Date.now() + 60000;
      for (;;) {
        const state = this.step(watch.instance, context);
        this.drainEvents(watch.instance, context);
        if (state === 1) {
          const pending = watch.pending;
          const request = this.service(watch.instance, context).catch(() => {}).finally(() => pending.delete(request));
          pending.add(request);
          await request;
        }
        const active = [...this.processGroups.keys()].some((owner) => owner.startsWith(prefix));
        if (!active && state !== 1) break;
        if (Date.now() >= deadline) break;
        await new Promise((resolveWait) => setTimeout(resolveWait, 1));
      }
      await Promise.race([Promise.all([...watch.pending]), new Promise((resolveWait) => setTimeout(resolveWait, 100))]);
    }
    watch.cancellation.abort();
    await Promise.all(watch.pending);
    this.exports.kame_wasm_watch_cancel(watch.instance);
    await this.cleanupInstance(watch.instance, watch.context);
    this.exports.kame_wasm_instance_free(watch.instance);
    watch.externalSignal?.removeEventListener('abort', watch.cancel);
  }

  copyResult(instance) {
    const call = (handle, dst, dstLen, lengthPointer) => this.exports.kame_wasm_result_copy(handle, dst, dstLen, lengthPointer);
    return this.copyQuery(call, instance);
  }

  async runSession(fragments, inv, context) {
    if (!this.exports.kame_wasm_session_compile) throw Object.assign(new Error('runner session ABI unavailable'), { code: 'FEATURE_UNSUP' });
    const instance = this.exports.kame_wasm_instance_create();
    if (instance === 0n) throw Object.assign(new Error('cannot create WASM instance'), { code: 'NO_MEMORY' });
    const pending = new Set();
    let disposed;
    const disposal = new Promise(resolve => { disposed = resolve; });
    invocationDisposals.add(disposal);
    const cancellation = new AbortController();
    invocationCancellations.add(cancellation);
    context.concurrent = true;
    context.signal = cancellation.signal;
    let hostError, primaryError, primaryDiagnostic, terminationStatus = -1;
    try {
      if (this.exports.kame_wasm_source_compile(instance, 0, 0) !== 0) throw this.compileFailure(instance, 'PARSE_ERR');
      this.registerPlugins(instance, context);
      const directory = this.write(process.cwd(), 'runDirectory');
      if (this.exports.kame_wasm_set_directory(instance, directory.pointer, directory.length) !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
      this.inspectionGrant(instance, '', '');
      for (const grant of context.portableGrants) {
        if (grant.names.length === 0) this.inspectionGrant(instance, grant.capability, '');
        else for (const name of grant.names) this.inspectionGrant(instance, grant.capability, name);
      }
      const environment = Object.entries(process.env).map(([name, value]) => `${name}=${value}`);
      environment.push(...inv.environment);
      const descriptor = this.write(JSON.stringify({ fragments, compositionDiscoveries: context.compositionDiscoveries, dataInput: Number.isSafeInteger(context.inputFD) && context.inputFD >= 0 ? 1 : 0, args: inv.args, jobs: inv.jobs, shell: inv.shell, requireRuleWork: inv.requireRuleWork ? 1 : 0, requireProcessWork: inv.requireProcessWork ? 1 : 0, toolOverrides: inv.toolOverrides, buildDefines: inv.name === 'render' ? [] : inv.defines, parameters: inv.parameters, environment, captureLimit: inv.captureLimit ?? context.captureLimit ?? 0, printResult: inv.printResult ? 1 : 0, json: inv.json ? 1 : 0, dryRun: inv.dryRun ? 1 : 0, force: inv.force ? 1 : 0, trackTimings: context.api === true ? 0 : 1, timeoutMS: inv.timeoutMS ?? 0, retryCount: inv.retryCount ?? 0, retainBytes: inv.logLimit ?? 0 }), 'runDescriptor');
      if (await this.registerDeclarations(instance, context, () => this.exports.kame_wasm_session_compile(instance, descriptor.pointer, descriptor.length)) !== 0) {
        if (inv.json) {
          const failure = diagnosticError(this.instanceDiagnostic(instance), 'PARSE_ERR');
          this.drainEvents(instance, context);
          return failure.code === 'OPT_CONFLICT' ? 2 : 1;
        }
        throw this.compileFailure(instance, 'PARSE_ERR');
      }
      this.recordCaptureLimit(instance, context);
      context.streaming = true;
      context.human = !inv.json;
      context.render = inv.name === 'render';
      let last;
      const deadline = inv.timeoutMS > 0 ? performance.now() + inv.timeoutMS : Infinity;
      const count = this.exports.kame_wasm_session_work_count(instance);
      for (let i = 0; i < count; i++) {
        const kind = this.exports.kame_wasm_session_work_kind(instance, i);
        if (this.exports.kame_wasm_session_work_begin(instance, i) !== 0) throw diagnosticError(this.instanceDiagnostic(instance), 'HOST_FAIL');
        for (;;) {
          context.timeoutMS = Number.isFinite(deadline) ? Math.max(1, Math.ceil(deadline - performance.now())) : 0;
          if (performance.now() >= deadline) throw Object.assign(new Error('invocation timed out'), { code: 'RECIPE_TIMEOUT' });
          await this.waitReady(instance, context);
          const state = this.step(instance, context);
          this.drainEvents(instance, context);
          this.drainExpressionEffects(instance);
          if (state === 2) break;
          if (hostError) throw hostError;
          if (state === 1) {
            const request = this.service(instance, context).catch((error) => { hostError = error; }).finally(() => pending.delete(request));
            pending.add(request);
            await Promise.resolve();
          } else if (pending.size) {
            await Promise.race([...pending, new Promise((resolve) => setTimeout(resolve, 10))]);
          }
        }
        const exitStatus = this.exports.kame_wasm_session_exit_status?.(instance) ?? -1;
        if (exitStatus >= 0) { terminationStatus = exitStatus; return exitStatus; }
        const bytes = this.copyResult(instance);
        if (!inv.json && !inv.dryRun && kind === 2) stdout.write(bytes);
        else if (!inv.json && !inv.dryRun && kind === 1) last = bytes;
      }
      if (inv.name === 'render') {
        if (jsonMode) writeDataResult('render-result', { source: fragments[0]?.name ?? '<stdin>', action: inv.check ? 'check' : 'render' }, context.renderData, !inv.check);
        else if (inv.check) stderr.write(`${styled('status.success', 'done')} render check ${fragments[0]?.name ?? '<stdin>'}\n`);
        else if (last !== undefined) rawPublication(stdout, last);
      } else if (last !== undefined) rawPublication(stdout, last);
      return 0;
    } catch (error) {
      if (error.code === 'RECIPE_TIMEOUT') this.exports.kame_wasm_finalization_tick?.(instance, process.hrtime.bigint(), 2);
      primaryError = error;
      primaryDiagnostic = lastDiagnostic;
      if (inv.json && lastDiagnostic !== null) return processExitStatus(lastDiagnostic, inv.name === 'run');
      throw error;
    } finally {
      cancellation.abort();
      await Promise.all(pending);
      try {
        try {
          const diagnostic = await this.cleanupInstance(instance, context);
          if (diagnostic?.termination && terminationStatus >= 0) { /* Reported by the exited work; preserve its terminal status. */ }
          else if (diagnostic && primaryError) primaryError.diagnostics = [{ ...diagnostic, code: primaryError.code, message: primaryError.message }];
          else if (diagnostic && !interruptedStatus) throw Object.assign(new Error(diagnostic.message), { code: diagnostic.code, diagnostics: [diagnostic] });
        }
        catch (error) { if (!primaryError && !interruptedStatus) throw error; reportWatchError(error); }
      } finally {
        invocationCancellations.delete(cancellation);
        this.exports.kame_wasm_instance_free(instance);
        if (primaryError) lastDiagnostic = primaryDiagnostic;
        disposed();
        invocationDisposals.delete(disposal);
      }
    }
  }

  async selfTest() {
    const info = this.abiInfo();
    const context = { grants: { read: true, write: true, run: true, env: true } };
    const pure = this.decode0(await this.evaluate('', 'join ":" ["a", "b"]', context));
    const expression = this.decode0(await this.evaluate('', 'count [1, 2, 3]', context));
    return { ...info, selfTest: { pure, expression } };
  }

  decode0(bytes) {
    return new TextDecoder().decode(bytes);
  }
}

function terminatePluginChild(child) {
  if (!child || child.pid === undefined) return undefined;
  if (process.platform === 'win32') return signalProcessTree(child, 'SIGKILL');
  signalProcessTree(child, 'SIGTERM');
  const timer = setTimeout(() => {
    signalProcessTree(child, 'SIGKILL');
  }, 100);
  timer.unref();
  return timer;
}

function runPluginProcess(invocation, executable, responseLimit, signal, cwd, finalizing = false) {
  return new Promise((resolveResponse, rejectResponse) => {
    if (signal.aborted) { rejectResponse(new Error('cancelled')); return; }
    const child = spawn(executable[0], executable.slice(1), { stdio: ['pipe', 'pipe', 'pipe'], detached: true, shell: false, cwd: cwd ?? process.cwd() });
    track(child, undefined, finalizing);
    const output = [];
    let outputBytes = 0;
    let overflow = false;
    let forceKillTimer;
    let killCompletion = Promise.resolve();
    const stopChild = () => {
      const stopping = terminatePluginChild(child);
      if (stopping && typeof stopping.then === 'function') killCompletion = stopping;
      else forceKillTimer ??= stopping;
    };
    child.stdout.on('data', (chunk) => {
      outputBytes += chunk.length;
      if (outputBytes > responseLimit + 1) {
        overflow = true;
        stopChild();
      } else output.push(Buffer.from(chunk));
    });
    // Drain stderr so a noisy plugin cannot block. It is deliberately omitted
    // from both the returned diagnostic and the public result.
    child.stderr.resume();
    const abort = () => stopChild();
    signal.addEventListener('abort', abort, { once: true });
    child.once('error', () => {
      clearTimeout(forceKillTimer);
      signal.removeEventListener('abort', abort);
      rejectResponse(new Error('plugin process failed'));
    });
    child.once('close', async (code, signalName) => {
      clearTimeout(forceKillTimer);
      await killCompletion;
      signal.removeEventListener('abort', abort);
      if (signal.aborted) { rejectResponse(new Error('plugin process cancelled')); return; }
      if (overflow) { rejectResponse(Object.assign(new Error('plugin response too large'), { code: 'PLUGIN_LIMIT' })); return; }
      if (code !== 0 || signalName !== null) { rejectResponse(new Error('plugin process failed')); return; }
      const bytes = Buffer.concat(output);
      let text;
      try { text = new TextDecoder('utf-8', { fatal: true }).decode(bytes); }
      catch { rejectResponse(Object.assign(new Error('invalid plugin response encoding'), { code: 'PLUGIN_PROTOCOL' })); return; }
      if (!text.endsWith('\n') || text.slice(0, -1).includes('\n') || text.endsWith('\n\n')) { rejectResponse(Object.assign(new Error('invalid plugin response record'), { code: 'PLUGIN_PROTOCOL' })); return; }
      try { resolveResponse(JSON.parse(text.slice(0, -1))); }
      catch { rejectResponse(Object.assign(new Error('invalid plugin response record'), { code: 'PLUGIN_PROTOCOL' })); }
    });
    child.stdin.once('error', () => {});
    child.stdin.end(`${JSON.stringify(invocation)}\n`);
  });
}

function apiContext(options, signal) {
  const cwd = resolve(options.cwd ?? process.cwd());
  const grants = { read: false, write: false, run: false, env: false };
  const portableGrants = [];
  const roots = { read: [], write: [], run: [] };
  for (const grant of options.grants ?? []) {
    if (!grant || !['read', 'write', 'run', 'env'].includes(grant.capability)) throw Object.assign(new Error('invalid capability grant'), { code: 'OPT_VALUE_INVALID' });
    const names = [...(grant.names ?? [])];
    if (names.some((name) => typeof name !== 'string')) throw Object.assign(new Error('grant paths must be strings'), { code: 'OPT_VALUE_INVALID' });
    grants[grant.capability] = true;
    portableGrants.push({ capability: grant.capability, names });
    if (grant.capability === 'read' || grant.capability === 'write' || grant.capability === 'run') {
      roots[grant.capability].push(...names.map((name) => resolve(cwd, name)));
    }
  }
  const grantRoots = (capability) => !grants[capability] || portableGrants.some((grant) => grant.capability === capability && grant.names.length === 0)
    ? null : roots[capability];
  const readRoots = grantRoots('read');
  return {
    api: true,
    cwd,
    grants,
    portableGrants,
    readRoots,
    sourceRoots: grants.read ? readRoots : [],
    writeRoots: grantRoots('write'),
    runRoots: grantRoots('run'),
    environment: [...(options.environment ?? [])],
    shell: [...(options.shell ?? [])],
    plugins: options.plugins ?? [],
    pluginCallbacks: options.pluginCallbacks ?? {},
    toolCache: new Map(),
    events: [],
    signal,
    hostRequest: options.hostRequest,
    json: false,
    human: false,
    captureLimit: options.captureLimit ?? 0,
  };
}

export class Kame {
  constructor(module) {
    this.module = module;
    this.programs = new Set();
    this.operations = new Set();
    this.watches = new Set();
    this.disposed = false;
  }

  static async create(options = {}) {
    const path = options.wasmPath ? resolve(options.wasmPath) : wasmPath;
    return new Kame(await Module.load(path));
  }

  assertLive() {
    if (this.disposed) throw Object.assign(new Error('Kame object has been disposed'), { code: 'DISPOSED' });
  }

  async operation(program, options, callback) {
    this.assertLive();
    if (program?.disposed) throw Object.assign(new Error('Kame program has been disposed'), { code: 'DISPOSED' });
    if (program && (program.watchPending || [...this.watches].some((watch) => watch.program === program && !watch.closed))) throw Object.assign(new Error('close the active watch before starting another operation'), { code: 'BUSY' });
    const controller = new AbortController();
    const external = options?.signal;
    const abort = () => controller.abort();
    external?.addEventListener('abort', abort, { once: true });
    if (external?.aborted) controller.abort();
    const token = { program, controller, promise: null };
    const context = apiContext(options ?? {}, controller.signal);
    token.promise = Promise.resolve().then(() => {
      if (controller.signal.aborted) throw Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' });
      return callback(context);
    });
    this.operations.add(token);
    try {
      return await token.promise;
    } finally {
      external?.removeEventListener('abort', abort);
      this.operations.delete(token);
    }
  }

  async parse(language, source, options = {}) {
    return this.operation(null, options, async (context) => {
      const module = await this.module.fresh();
      if (context.signal.aborted) throw Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' });
      const bytes = await module.parse(language, options.name ?? 'input.km', source);
      return JSON.parse(module.decode0(bytes));
    });
  }

  async format(language, source, options = {}) {
    return this.operation(null, options, async (context) => {
      const module = await this.module.fresh();
      if (context.signal.aborted) throw Object.assign(new Error('invocation cancelled'), { code: 'EXEC_CANCELLED' });
      const bytes = await module.format(language, options.name ?? 'input.km', source, options.indentStyle ?? 'tab', options.indentWidth ?? 4);
      return module.decode0(bytes);
    });
  }

  async compile(source, options = {}) {
    const name = options.name ?? 'input.km';
    const language = options.language ?? 'km';
    if (!['km', 'expr', 'kash', 'template'].includes(language)) {
      throw diagnosticError('unsupported compilation language', 'OPT_VALUE_INVALID');
    }
    return this.operation(null, options, async (context) => {
      const module = await this.module.fresh();
      const bytes = await module.parse(language === 'km' ? 'km-file' : language, name, source);
      const ast = JSON.parse(module.decode0(bytes));
      const error = ast.diagnostics?.find((diagnostic) => diagnostic.severity === 'error');
      if (error) throw Object.assign(new Error(error.message), { code: error.code, diagnostics: ast.diagnostics });
      let buildSource = source;
      if (language === 'km') {
        const hasModuleDeclaration = ast.ast.items.some((item) => ['import', 'from', 'export'].includes(item.kind));
        if (ast.ast.items.some((item) => item.loadsSources)) {
          context.declarationScans = new Map();
          const selection = { defines: [], environment: context.environment, parts: [], context, discoveries: [] };
          buildSource = await expandSessionIncludes(module, context.cwd, name, source, 'km', [], isAbsolute(name), true, selection);
          buildSource.compositionDiscoveries = selection.discoveries;
        } else if (hasModuleDeclaration || isAbsolute(name)) {
          buildSource = [{ name, text: source, lang: 'km', ...(isAbsolute(name) ? { sourceDirectory: dirname(name) } : {}) }];
        }
      }
      const program = new KameProgram(this, module, buildSource, name, language, ast, context.sourceRoots);
      if (language === 'km') {
        const instance = module.exports.kame_wasm_instance_create();
        if (instance === 0n) throw Object.assign(new Error('cannot create WASM instance'), { code: 'NO_MEMORY' });
        try {
          module.compileBuild(instance, program.source, name, context);
          if (module.exports.kame_wasm_set_forwarding(instance, 1) !== 0) throw module.compileFailure(instance, 'HOST_FAIL');
          // Opening validates until a declaration needs an invocation's host.
          const status = module.exports.kame_wasm_prepare(instance);
          if (status !== 0 && status !== 6) throw module.compileFailure(instance, 'PARSE_ERR');
        } finally {
          module.exports.kame_wasm_instance_free(instance);
        }
      }
      this.programs.add(program);
      return program;
    });
  }

  async dispose() {
    if (!this.disposePromise) this.disposePromise = this.disposeOwned();
    return this.disposePromise;
  }

  async disposeOwned() {
    this.disposed = true;
    for (const operation of this.operations) operation.controller.abort();
    await Promise.allSettled([...this.watches].map((watch) => watch.close()));
    await Promise.allSettled([...this.operations].map((operation) => operation.promise));
    await Promise.allSettled([...this.programs].map((program) => program.dispose()));
    this.module = null;
  }
}

export class KameProgram {
  #sourceRoots;

  constructor(owner, module, source, name, language, ast, sourceRoots = []) {
    this.owner = owner;
    this.module = module;
    this.source = Array.isArray(source) ? source : `${source}`;
    this.name = `${name}`;
    this.language = language;
    this._ast = structuredClone(ast);
    this.#sourceRoots = sourceRoots;
    this.disposed = false;
    this.tail = Promise.resolve();
  }

  async serialized(callback) {
    const previous = this.tail;
    let release;
    this.tail = new Promise((resolveSerial) => { release = resolveSerial; });
    await previous;
    try { return await callback(); }
    finally { release(); }
  }

  get ast() {
    this.owner.assertLive();
    if (this.disposed) throw Object.assign(new Error('Kame program has been disposed'), { code: 'DISPOSED' });
    return structuredClone(this._ast);
  }

  async evaluate(expression, options = {}) {
    return this.owner.operation(this, options, async (context) => this.serialized(async () => {
      // Isolate operation state; never reset an allocator that an active watch
      // or another owner can still use. Long-lived watches reuse their buffers.
      const module = await this.module.fresh();
      this.module = module;
      context.sourceRoots = this.#sourceRoots;
      const result = await module.evaluate(this.source, expression, context, this.name);
      return module.decode0(result);
    }));
  }

  async build(targets, options = {}) {
    const requested = Array.isArray(targets) ? [...targets] : [targets];
    if (requested.some((target) => typeof target !== 'string')) throw Object.assign(new Error('build targets must be strings'), { code: 'OPT_VALUE_INVALID' });
    return this.owner.operation(this, options, async (base) => this.serialized(async () => {
      const module = await this.module.fresh();
      this.module = module;
      base.sourceRoots = this.#sourceRoots;
      const results = await module.materializeMany(this.source, requested, base, this.name);
      return { results: results.map((result, index) => ({ target: requested[index], kind: result.kind, value: module.decode0(result.bytes) })), events: structuredClone(base.events) };
    }));
  }

  async watch(targets, options = {}) {
    this.owner.assertLive();
    if (this.disposed) throw Object.assign(new Error('Kame program has been disposed'), { code: 'DISPOSED' });
    if (this.watchPending || [...this.owner.watches].some((watch) => watch.program === this && !watch.closed)) throw Object.assign(new Error('a watch is already active for this program'), { code: 'BUSY' });
    const names = Array.isArray(targets) ? [...targets] : [targets];
    if (names.some((target) => typeof target !== 'string')) throw Object.assign(new Error('watch targets must be strings'), { code: 'OPT_VALUE_INVALID' });
    const controller = new AbortController();
    const external = options.signal;
    const abort = () => controller.abort();
    external?.addEventListener('abort', abort, { once: true });
    if (external?.aborted) controller.abort();
    const context = apiContext(options, controller.signal);
    context.sourceRoots = this.#sourceRoots;
    this.watchPending = true;
    const token = { program: this, controller, promise: null };
    token.promise = this.serialized(async () => {
      if (controller.signal.aborted || this.disposed || this.owner.disposed) throw Object.assign(new Error('watch creation cancelled'), { code: 'EXEC_CANCELLED' });
      const module = await this.module.fresh();
      this.module = module;
      const watch = await module.beginWatch(this.source, names, this.name, context);
      if (controller.signal.aborted || this.disposed || this.owner.disposed) {
        await module.disposeWatch(watch);
        throw Object.assign(new Error('watch creation cancelled'), { code: 'EXEC_CANCELLED' });
      }
      const apiWatch = new KameWatch(this, watch, controller, external, abort);
      this.owner.watches.add(apiWatch);
      return apiWatch;
    });
    this.owner.operations.add(token);
    try {
      return await token.promise;
    } catch (error) {
      external?.removeEventListener('abort', abort);
      throw error;
    } finally {
      this.watchPending = false;
      this.owner.operations.delete(token);
    }
  }

  async dispose() {
    if (!this.disposePromise) this.disposePromise = this.disposeOwned();
    return this.disposePromise;
  }

  async disposeOwned() {
    this.disposed = true;
    await Promise.allSettled([...this.owner.watches].filter((watch) => watch.program === this).map((watch) => watch.close()));
    const operations = [...this.owner.operations].filter((operation) => operation.program === this);
    for (const operation of operations) operation.controller.abort();
    await Promise.allSettled(operations.map((operation) => operation.promise));
    this.owner.programs.delete(this);
    this.source = '';
    this._ast = null;
    this.#sourceRoots = [];
    this.module = null;
  }
}

export class KameWatch {
  constructor(program, watch, controller, externalSignal, abort) {
    this.program = program;
    this.module = program.module;
    this.watch = watch;
    this.controller = controller;
    this.externalSignal = externalSignal;
    this.abort = abort;
    this.closed = false;
    this.started = false;
    this.registrationInvalidated = false;
  }

  assertLive() {
    if (this.closed || this.program.disposed || this.program.owner.disposed) throw Object.assign(new Error('Kame watch has been disposed'), { code: 'DISPOSED' });
  }

  snapshot() {
    this.assertLive();
    return this.module.watchSnapshot(this.watch);
  }

  invalidate(resources) {
    this.assertLive();
    const changes = structuredClone(resources);
    if (!Array.isArray(changes) || !changes.some((item) => isDeclarationWatchResource(item?.kind))) {
      this.module.invalidateWatch(this.watch, changes);
      return;
    }
    const declarations = new Set(this.snapshot().declarations.map((item) => watchKey(item.kind, item.name)));
    if (changes.some((item) => isDeclarationWatchResource(item?.kind) && !declarations.has(watchKey(item.kind, item.name)))) {
      throw Object.assign(new Error('unknown declaration discovery resource'), { code: 'PARSE_ERR' });
    }
    const runtime = changes.filter((item) => !isDeclarationWatchResource(item?.kind));
    if (runtime.length) this.module.invalidateWatch(this.watch, runtime);
    this.registrationInvalidated = true;
  }

  async next() {
    this.assertLive();
    const module = this.module;
    while (!this.closed && !this.controller.signal.aborted) {
      if (this.registrationInvalidated) {
        this.registrationInvalidated = false;
        const context = { ...this.watch.context, signal: this.controller.signal };
        await module.reloadWatch(this.watch, this.program.source, this.watch.targets, this.program.name, context);
        if (this.closed || this.controller.signal.aborted) break;
        this.started = false;
      }
      const state = module.drainWatch(this.watch);
      if (state === 1) module.serviceWatchRequest(this.watch);
      if (this.watch.hostError) throw this.watch.hostError;
      if (!this.started || this.watch.context.events.length !== 0) {
        const events = this.watch.context.events.splice(0);
        this.started = true;
        return { done: false, value: { snapshot: this.snapshot(), events: structuredClone(events) } };
      }
      if (this.watch.pending.size) await Promise.race([...this.watch.pending, new Promise((resolveWait) => setTimeout(resolveWait, 10))]);
      else await new Promise((resolveWait) => setTimeout(resolveWait, 10));
    }
    return { done: true, value: undefined };
  }

  [Symbol.asyncIterator]() { return this; }

  async close() {
    if (!this.closePromise) this.closePromise = this.closeOwned();
    return this.closePromise;
  }

  async closeOwned() {
    this.closed = true;
    this.controller.abort();
    await this.module.disposeWatch(this.watch);
    this.externalSignal?.removeEventListener('abort', this.abort);
    this.program.owner.watches.delete(this);
    this.module = null;
    this.watch = null;
  }
}

// runProcessDirect services a process request without an event stream; used by
// expression evaluation, which has no target program to emit events for.
function runProcessDirect(script, context) {
  if (context.signal?.aborted) return Promise.resolve({ ok: false, code: 'EXEC_CANCELLED', message: 'invocation cancelled' });
  const cwd = context.cwd ?? process.cwd();
  const directoryFailure = processDirectoryFailure(cwd);
  if (directoryFailure) return Promise.resolve({ ok: false, code: 'HOST_FAIL', message: directoryFailure });
  return new Promise((resolveRun) => {
    const shell = context.shell.length !== 0 ? context.shell : defaultShell();
    const childEnv = context.environmentExact ? {} : { ...process.env };
    for (const entry of context.environment) {
      const at = entry.indexOf('=');
      if (at > 0) childEnv[entry.slice(0, at)] = entry.slice(at + 1);
    }
    const child = spawn(shell[0], [...shell.slice(1), script], { stdio: ['ignore', 'pipe', 'pipe'], env: childEnv, cwd, detached: true });
    track(child, undefined, context.finalizing);
    const out = [];
    let failure = null;
    let killCompletion = Promise.resolve();
    const cancelled = () => { killCompletion = Promise.resolve(signalProcessTree(child, 'SIGKILL')); };
    context.signal?.addEventListener('abort', cancelled, { once: true });
    if (context.signal?.aborted) cancelled();
    child.stdout.on('data', (chunk) => out.push(chunk));
    child.stderr.on('data', () => {});
    child.once('error', (error) => { failure = error; });
    child.once('close', async (status) => {
      await killCompletion;
      context.signal?.removeEventListener('abort', cancelled);
      if (context.signal?.aborted) resolveRun({ ok: false, code: 'EXEC_CANCELLED', message: 'invocation cancelled' });
      else if (failure !== null) resolveRun({ ok: false, code: 'HOST_FAIL', message: failure.message });
      else if (status !== 0) resolveRun({ ok: false, code: 'RECIPE_FAIL', message: `process exited with status ${status}` });
      else resolveRun({ ok: true, text: Buffer.concat(out).toString('utf8') });
    });
  });
}

function defaultShell() {
  return process.platform === 'win32'
    ? [env.ComSpec || 'cmd.exe', '/d', '/s', '/c']
    : ['/bin/sh', '-c'];
}

function processDirectoryFailure(directory) {
  try {
    if (statSync(directory).isDirectory()) return '';
    return `cannot start process: working directory ${JSON.stringify(directory)} is not a directory`;
  } catch (error) {
    const prefix = `cannot start process: working directory ${JSON.stringify(directory)}`;
    if (error.code === 'ENOENT') return `${prefix} does not exist`;
    if (error.code === 'ENOTDIR') return `${prefix} is not a directory`;
    if (error.code === 'EACCES' || error.code === 'EPERM') return `${prefix} is not accessible: permission denied`;
    return `${prefix} could not be inspected: ${error.message}`;
  }
}

// Structured requests never cross a shell-text boundary. Captured stdout is
// bounded and private; stderr is forwarded while the child is still running.
function processDeadline(milliseconds, callback) {
  const deadline = performance.now() + milliseconds;
  let timer;
  const arm = () => {
    const remaining = deadline - performance.now();
    if (remaining <= 0) callback();
    else timer = setTimeout(arm, Math.min(remaining, 2147483647));
  };
  arm();
  return () => clearTimeout(timer);
}

const stageChunkLimit = 32 * 1024;

function parseStageExchange(payload) {
  const exchange = JSON.parse(payload);
  const { process, stage, op, bytes, status, signal, cancelled, frame } = exchange;
  if (!Number.isSafeInteger(process) || process <= 0 || !Number.isSafeInteger(stage) || stage < 0 ||
      !['read', 'watch', 'stdout', 'stderr', 'finish'].includes(op) || typeof bytes !== 'string' ||
      (frame !== undefined && (op !== 'read' || ![':lines', ':nul'].includes(frame))) ||
      bytes.length > Math.ceil(stageChunkLimit / 3) * 4 || typeof cancelled !== 'boolean' ||
      !Number.isInteger(status) || status < 0 || status > 255 || !Number.isInteger(signal) || signal < 0 || signal >= 128) {
    throw new Error('invalid stage exchange');
  }
  const chunk = Buffer.from(bytes, 'base64');
  if (chunk.toString('base64') !== bytes ||
      (op === 'stdout' || op === 'stderr' ? chunk.length === 0 || chunk.length > stageChunkLimit : chunk.length !== 0) ||
      (op === 'finish' ? (signal && status !== 128 + signal) || (cancelled && status !== 0) : status || signal || cancelled)) {
    throw new Error('invalid stage exchange');
  }
  return { ...exchange, chunk };
}

async function readStageChunk(input, frame, signal) {
  if (!input) return null;
  const chunk = Buffer.allocUnsafe(stageChunkLimit);
  const delimiter = frame === ':lines' ? 10 : 0;
  let size = 0;
  // A framed read shares the descriptor with nested subprocesses. Read
  // through one delimiter so the next consumer sees the remaining bytes.
  while (!signal.aborted) {
    try {
      const count = readSync(input.recordFD, chunk, size, frame ? 1 : chunk.length, null);
      size += count;
      if (!count || !frame || size === chunk.length || chunk[size - 1] === delimiter) {
        return size ? chunk.subarray(0, size) : null;
      }
      if (size % 4096 === 0) await new Promise((resolve) => setImmediate(resolve));
    } catch (error) {
      if (!['EAGAIN', 'EWOULDBLOCK', 'EINTR'].includes(error.code)) throw error;
      await new Promise((resolve) => setTimeout(resolve, 1));
    }
  }
  return null;
}

function callableStagePorts(input, ownsInput, output, errorOutput, outputPath, complete, measure) {
  const streams = new Set([output, errorOutput]);
  const controller = new AbortController();
  const inputController = new AbortController();
  let resolveOutput, rejectOutput, watchTimer;
  const watchedOutput = new Promise((resolve, reject) => { resolveOutput = resolve; rejectOutput = reject; });
  let busy = false;
  let ended = false;
  let outputClosed = false;
  const errors = new Map();
  for (const stream of streams) stream.on('error', (error) => { if (!errors.has(stream)) errors.set(stream, error); });
  const close = (result) => {
    if (ended) return;
    ended = true;
    controller.abort();
    inputController.abort();
    clearInterval(watchTimer);
    resolveOutput(outputClosed || result.outcome === 2 ? null : true);
    if (input && ownsInput) {
      closeSync(input.fd);
      if (input.recordFD !== input.fd) closeSync(input.recordFD);
    }
    void Promise.all(Array.from(streams, (stream) => stream.closed ? undefined : new Promise((resolve) => {
      stream.once('close', resolve);
      stream.destroy();
    }))).then(() => complete(result));
  };
  const retireOutput = () => {
    if (ended || outputClosed) return;
    outputClosed = true;
    clearInterval(watchTimer);
    resolveOutput(null);
    inputController.abort();
  };
  const checkOutput = () => {
    // A nonblocking writer open fails with ENXIO when a FIFO has no readers.
    // It does not write a probe byte or change either endpoint's flags.
    try { closeSync(openSync(outputPath, fsConstants.O_WRONLY | fsConstants.O_NONBLOCK)); }
    catch (error) {
      if (error.code === 'ENXIO') retireOutput();
      else {
        clearInterval(watchTimer);
        rejectOutput(new Error('cannot check callable output FIFO', { cause: error }));
      }
    }
  };
  const writer = (port, op) => (chunk, next) => {
    if (ended || port.destroyed) {
      if (port === output) retireOutput();
      next(Object.assign(new Error('callable output is closed'), { code: 'EPIPE' }));
      return;
    }
    port.write(chunk, (error) => {
      if (!error) measure(op, chunk.length);
      else if (port === output && ['EPIPE', 'ECONNRESET', 'ERR_STREAM_DESTROYED'].includes(error.code)) retireOutput();
      next(error);
    });
  };
  return {
    close,
    input,
    stdoutRoute: writer(output, 'stdout'),
    stderrRoute: writer(errorOutput, errorOutput === output ? 'stdout' : 'stderr'),
    signal: controller.signal,
    get ended() { return ended; },
    async exchange({ op, chunk, status, signal, cancelled, frame }) {
      if (op === 'watch') {
        if (outputPath && !watchTimer && !ended && !outputClosed) {
          watchTimer = setInterval(checkOutput, 10);
          checkOutput();
        }
        return watchedOutput;
      }
      if (ended) return null;
      if (busy) throw new Error('process stage exchange already active');
      busy = true;
      try {
        if (op === 'finish') {
          close(cancelled || outputClosed ? { status: 0, signal: 0, outcome: 2 } : { status, signal, outcome: 0 });
          return true;
        }
        if (op === 'read') {
          const result = await readStageChunk(input, frame, inputController.signal);
          if (outputClosed && !ended) throw Object.assign(new Error('callable output consumer closed'), { code: 'EXEC_CANCELLED' });
          if (result) input.measure?.(result.length);
          return result;
        }
        const port = op === 'stdout' ? output : errorOutput;
        if (errors.has(port)) throw errors.get(port);
        if (port.destroyed) return null;
        await new Promise((resolve, reject) => port.write(chunk, (error) => error ? reject(error) : resolve()));
        measure(port === output ? 'stdout' : op, chunk.length);
        return true;
      } catch (error) {
        if (ended || ['EPIPE', 'ECONNRESET', 'ERR_STREAM_DESTROYED'].includes(error.code)) return null;
        throw error;
      } finally {
        busy = false;
      }
    },
  };
}

// Validate the wire graph before opening files or launching any stage. The
// portable evaluator owns language semantics; this is the host trust boundary.
// JavaScript-side mirror of host/operators.go: the native and JS hosts receive
// the same wire kinds and must enforce the same cardinality rules.
function prepareByteTopology(stages, context) {
  const invalid = (code = 'KASH_MUX_ARITY') => { throw Object.assign(new Error('invalid process graph topology'), { code }); };
  if (context.kinds === undefined) { if ([32, 33, 34, 35, 36, 37, 38].includes(context.wireKind) || context.failurePolicy !== undefined) invalid(); return null; }
  if (context.wireKind === 34 && !Array.isArray(context.buffers)) invalid();
  if (context.wireKind === 35 && (!Array.isArray(context.overflows) || !Array.isArray(context.bufferItems))) invalid();
  if ([36, 37, 38].includes(context.wireKind) && [context.orders, context.buffers, context.overflows, context.bufferItems].some((policy) => !Array.isArray(policy))) invalid();
  const failurePolicy = context.failurePolicy === undefined ? 0 : context.failurePolicy;
  if (!Number.isSafeInteger(failurePolicy) || failurePolicy < 0 || failurePolicy > 1 || (context.wireKind === 37 && context.failurePolicy !== 1)) invalid();
  if (context.wireKind === 38 && context.failurePolicy === undefined) invalid();
  if (process.platform === 'win32') throw Object.assign(new Error('streaming process graphs are not supported by this Windows host'), { code: Array.isArray(context.edges) && context.edges.some((edge) => Array.isArray(edge) && edge[2] > 0) ? 'KASH_STREAM_OPERAND_UNSUPPORTED' : 'HOST_FAIL' });
  const { kinds, edges, setup } = context;
  if (!Array.isArray(stages) || !stages.length || !Array.isArray(kinds) || kinds.length !== stages.length || !Array.isArray(edges) || !Array.isArray(setup) || setup.length !== stages.length || context.input || context.output) invalid();
  if ((context.wireKind === 38 && !kinds.includes('each')) || (context.wireKind !== undefined && context.wireKind !== 38 && kinds.includes('each'))) invalid();
  const inputs = stages.map(() => []), outputs = stages.map(() => []);
  for (let i = 0; i < edges.length; i++) {
    const edge = edges[i];
    if (!Array.isArray(edge) || ![2, 3].includes(edge.length) || edge.slice(0, 2).some((node) => !Number.isInteger(node) || node < 0 || node >= stages.length)) invalid();
    const argument = edge[2] ?? 0;
    if (!Number.isSafeInteger(argument) || argument < 0 || (argument && (kinds[edge[1]] !== '' || !Array.isArray(stages[edge[1]]) || argument >= stages[edge[1]].length))) invalid();
    if (argument && inputs[edge[1]].some((previous) => edges[previous][2] === argument)) invalid('KASH_DOUBLE_CONSUME');
    outputs[edge[0]].push(i); inputs[edge[1]].push(i);
  }
  for (let i = 0; i < stages.length; i++) {
    if (!Array.isArray(stages[i]) || !['', 'merge', 'broadcast', 'balance', 'frame', 'encode', 'filter', 'copy', 'each', 'out', 'err', 'emit', 'callable'].includes(kinds[i])) invalid();
    if (!kinds[i] || ['each', 'emit', 'callable'].includes(kinds[i])) {
      const stdin = inputs[i].filter((edge) => !(edges[edge][2] ?? 0));
      if (kinds[i] === 'emit') {
        if (stages[i].length || typeof setup[i].emit !== 'string' || typeof setup[i].emitError !== 'boolean' ||
            Buffer.from(setup[i].emit, 'base64').toString('base64') !== setup[i].emit) invalid();
      } else if (kinds[i] === 'callable') {
        if (stages[i].length) invalid();
        if (setup[i].terminalAttach || setup[i].terminalForeground) invalid('KASH_TERMINAL_UNSUPPORTED');
      } else if (!stages[i].length) invalid();
      if (stdin.length > 1 || outputs[i].length > 1) invalid();
      if (kinds[i] === 'each' && stdin.length !== 1) invalid();
      if ((stdin.length && setup[i].input) || (outputs[i].length && setup[i].output)) invalid('KASH_DOUBLE_CONSUME');
    } else {
      if (stages[i].length || setup[i].input || (setup[i].output && kinds[i] !== 'copy')) invalid();
      if (kinds[i] === 'merge') { if (inputs[i].length < 2 || outputs[i].length !== 1) invalid(); }
      else if (kinds[i] === 'broadcast' || kinds[i] === 'balance') { if (inputs[i].length !== 1 || outputs[i].length < 2) invalid(); }
      else if (kinds[i] === 'filter') { if (inputs[i].length !== 1 || outputs[i].length !== 2) invalid(); }
      else if (kinds[i] === 'out' || kinds[i] === 'err') { if (inputs[i].length !== 1 || outputs[i].length !== 0) invalid(); }
      else if (inputs[i].length !== 1 || outputs[i].length > 1) invalid();
    }
  }
  const remaining = inputs.map((ports) => ports.length), ready = [];
  remaining.forEach((count, node) => { if (!count) ready.push(node); });
  for (let cursor = 0; cursor < ready.length; cursor++) for (const edge of outputs[ready[cursor]]) if (--remaining[edges[edge][1]] === 0) ready.push(edges[edge][1]);
  if (ready.length !== stages.length) invalid('KASH_GRAPH_CYCLE');
  const framed = context.framed ?? stages.map(() => false);
  if (!Array.isArray(framed) || framed.length !== stages.length || framed.some((value) => typeof value !== 'boolean')) invalid('KASH_FRAME_MISMATCH');
  for (const node of ready) {
    const inputKinds = inputs[node].map((edge) => framed[edges[edge][0]]);
    if (inputKinds.some((kind) => kind !== inputKinds[0])) invalid('KASH_FRAME_MISMATCH');
    const kind = kinds[node], input = inputKinds[0] ?? false;
    if ((kind === 'balance' || kind === 'each') && !input) invalid('KASH_FRAME_REQUIRED');
    if (framed[node] && !outputs[node].length) invalid('KASH_FRAME_MISMATCH');
    const expected = kind === 'frame' || kind === 'filter' ? true : ['encode', '', 'each', 'emit', 'callable'].includes(kind) ? false : input;
    if (framed[node] !== expected || (kind === 'frame' && input) || (['filter', 'encode'].includes(kind) && !input) || (['', 'emit', 'callable'].includes(kind) && input)) invalid('KASH_FRAME_MISMATCH');
  }
  const buffers = context.buffers === undefined ? stages.map(() => 0) : context.buffers;
  if (!Array.isArray(buffers) || buffers.length !== stages.length || buffers.some((budget, node) => !Number.isSafeInteger(budget) || budget < 0 || budget > 65536 || (budget && !['merge', 'broadcast', 'balance'].includes(kinds[node])))) invalid();
  const overflows = context.overflows === undefined ? stages.map(() => 0) : context.overflows;
  const bufferItems = context.bufferItems === undefined ? stages.map(() => 0) : context.bufferItems;
  if (!Array.isArray(overflows) || overflows.length !== stages.length || !Array.isArray(bufferItems) || bufferItems.length !== stages.length) invalid();
  for (let node = 0; node < stages.length; node++) {
    const policy = overflows[node], items = bufferItems[node];
    if (!Number.isSafeInteger(policy) || policy < 0 || policy > 3 || !Number.isSafeInteger(items) || items < 0 || items > 1024 || (!policy && items) || (policy && kinds[node] !== 'broadcast') || (policy === 3 && items > 1)) invalid();
    if (policy && !framed[node]) invalid('KASH_FRAME_REQUIRED');
  }
  const orders = context.orders === undefined ? stages.map(() => 0) : context.orders;
  if (!Array.isArray(orders) || orders.length !== stages.length || orders.some((order, node) => !Number.isSafeInteger(order) || order < 0 || order > 1 || (order && kinds[node] !== 'merge'))) invalid();
  if (orders.some((order, node) => order && !framed[node])) invalid('KASH_FRAME_REQUIRED');
  const edgeMetrics = edges.map(([from, to]) => [kinds[from] ? overflows[from] ? 3 : 1 : kinds[to] ? 2 : 0, 0, framed[from] ? 0 : -1, framed[from] ? 0 : -1, 0, 0, 0]);
  return { kinds, edges, inputs, outputs, framed, buffers, overflows, bufferItems, orders, edgeMetrics, failurePolicy };
}

function metricAdd(metric, field, amount) {
  if (!metric) return;
  if (amount > Number.MAX_SAFE_INTEGER - metric[field]) { metric[field] = Number.MAX_SAFE_INTEGER; metric[6] = 1; }
  else metric[field] += amount;
}

function metricWrite(metric, length) {
  if (!metric || ![1, 3].includes(metric[0])) return;
  metricAdd(metric, 1, length - (metric[2] >= 0 ? 4 : 0));
  if (metric[2] >= 0) metricAdd(metric, 2, 1);
}

// Paused merges, broadcasts, and balancing share one bounded pump. Each turn
// retains one chunk/record until its assigned destinations flush; incomplete
// records are bounded per input. Defaults are 16 KiB bytes / 64 KiB records.
function startByteMux(readers, writers, fail, done, kind = '', framed = false, item = null, budget = 0, overflow = 0, itemLimit = 0, metrics = null, setState = () => {}, order = 0, worker = null) {
  let cursor = 0, destination = 0, scheduled = false, pending = false, closing = false, disposed = false;
  const recordLimit = budget || 64 * 1024, byteLimit = budget || 16 * 1024;
  const queueLimit = itemLimit || (overflow === 3 ? 1 : 64);
  const queues = overflow ? writers.map(() => ({ pending: [], bytes: 0, writing: false, ending: false })) : [];
  const writerIndices = writers.map((_, index) => index);
  const states = readers.map(() => ({ data: framed || kind === 'frame' || kind === 'encode' || kind === 'each' ? Buffer.alloc(recordLimit + 4) : null, length: 0, need: 4, chunk: null, offset: 0 }));
  const operatorError = (status) => { fail(status); return null; };
  const readChunk = (reader, size, index) => {
    const chunk = reader.read(size), metric = metrics?.inputs[index];
    if (chunk !== null && metric?.[0] === 2) metricAdd(metric, 1, chunk.length);
    return chunk;
  };
  const readItem = (reader, state, index) => {
    if (kind === 'frame') {
      for (;;) {
        if (state.chunk === null) {
          state.chunk = readChunk(reader, Math.min(16 * 1024, reader.readableLength || 16 * 1024), index);
          state.offset = 0;
          if (state.chunk === null) {
            if (!reader.readableEnded || !state.length) return null;
            break;
          }
        }
        const newline = state.chunk.indexOf(10, state.offset);
        const end = newline < 0 ? state.chunk.length : newline + 1;
        const size = end - state.offset;
        if (state.length + size > recordLimit) return operatorError(121);
        state.chunk.copy(state.data, 4 + state.length, state.offset, end);
        state.length += size; state.offset = end;
        if (end === state.chunk.length) state.chunk = null;
        if (newline >= 0) break;
      }
      const valid = item(-1, state.data.subarray(4, 4 + state.length));
      if (valid < 0) return operatorError(-valid);
      state.data.writeUInt32LE(state.length, 0);
      const record = state.data.subarray(0, 4 + state.length);
      state.length = 0;
      return record;
    }
    if (!framed && kind !== 'encode' && kind !== 'each') return readChunk(reader, Math.min(byteLimit, reader.readableLength || byteLimit), index);
    for (;;) {
      const chunk = readChunk(reader, Math.min(state.need - state.length, reader.readableLength || state.need - state.length), index);
      if (chunk === null) {
        if (reader.readableEnded && state.length) return operatorError(124);
        return null;
      }
      chunk.copy(state.data, state.length); state.length += chunk.length;
      if (state.length < state.need) return null;
      if (state.need === 4) {
        const size = state.data.readUInt32LE(0);
        if (!size || size > 64 * 1024) return operatorError(121);
        if (size > recordLimit) return operatorError(126);
        state.need = 4 + size;
      } else {
        const record = state.data.subarray(kind === 'encode' || kind === 'each' ? 4 : 0, state.need);
        state.length = 0; state.need = 4;
        return record;
      }
    }
  };
  let outputs = writers.length;
  const dispose = () => {
    if (disposed) return;
    disposed = true;
    for (const queue of queues) { queue.pending.length = 0; queue.bytes = 0; }
    for (const stream of [...readers, ...writers]) stream.destroy();
  };
  // A copy must be able to finish after an upstream exit without waiting for
  // the graph cancellation that would otherwise drop unread bytes.
  dispose.retain = kind === 'copy';
  const error = (cause) => {
    if (disposed) return;
    dispose();
    fail(['EPIPE', 'ECONNRESET'].includes(cause.code) && !['out', 'err'].includes(kind) ? 'RECIPE_FAIL' : 'HOST_FAIL', `process operator I/O failed: ${cause.message}`);
  };
  const flushQueue = (index) => {
    const queue = queues[index], writer = writers[index];
    if (disposed || queue.writing || queue.ending) return;
    if (!queue.pending.length) {
      if (closing) { queue.ending = true; writer.end(() => writer.destroy()); }
      return;
    }
    const record = queue.pending.shift();
    queue.bytes -= record.length - 4;
    queue.writing = true;
    setState(3);
    writer.write(record, (cause) => {
      if (cause) error(cause);
      else metricWrite(metrics?.outputs[index], record.length);
      queue.writing = false;
      flushQueue(index);
      if (!queues.some((queue) => queue.writing || queue.pending.length)) setState(closing ? 1 : 2);
    });
  };
  const queueRecord = (record) => {
    const payload = record.length - 4;
    let retained;
    for (let index = 0; index < queues.length; index++) {
      const queue = queues[index];
      const metric = metrics?.outputs[index];
      if (overflow === 1 && (queue.pending.length === queueLimit || queue.bytes + payload > recordLimit)) { metricAdd(metric, 3, 1); continue; }
      // ponytail: shifts are bounded by 1024 records; use a ring if profiled hot.
      while (queue.pending.length && (overflow === 3 || queue.pending.length === queueLimit || queue.bytes + payload > recordLimit)) { queue.bytes -= queue.pending.shift().length - 4; metricAdd(metric, 3, 1); }
      retained ??= Buffer.from(record); // Never retain the mutable assembler view.
      queue.pending.push(retained); queue.bytes += payload;
      if (metric) { metric[4] = Math.max(metric[4], queue.bytes); metric[5] = Math.max(metric[5], queue.pending.length); }
      flushQueue(index);
    }
  };
  const schedule = () => {
    if (scheduled || pending || closing || disposed) return;
    scheduled = true;
    setImmediate(pump);
  };
  const pump = () => {
    scheduled = false;
    if (pending || closing || disposed) return;
    setState(1);
    for (let offset = 0; offset < readers.length; offset++) {
      const next = (cursor + offset) % readers.length, reader = readers[next];
      const chunk = readItem(reader, states[next], next);
      if (disposed) return;
      if (chunk === null) {
        if (order && !reader.readableEnded) { setState(2); return; }
        continue;
      }
      cursor = (next + 1) % readers.length;
      if (overflow) { queueRecord(chunk); schedule(); return; }
      pending = true;
      if (kind === 'each') {
        setState(1);
        worker(chunk, writers[0], () => { pending = false; schedule(); });
        return;
      }
      setState(3);
      let destinations = writerIndices;
      if (kind === 'filter') {
        const selected = item(0, chunk.subarray(4));
        if (selected < 0) { operatorError(-selected); return; }
        const index = selected ? 0 : 1;
        destinations = [index];
      } else if (kind === 'balance') {
        destinations = [destination];
        destination = (destination + 1) % writers.length;
      }
      let outstanding = destinations.length;
      for (const index of destinations) writers[index].write(chunk, (cause) => {
        if (cause) error(cause);
        else metricWrite(metrics?.outputs[index], chunk.length);
        if (--outstanding === 0) { pending = false; schedule(); }
      });
      return;
    }
    setState(overflow && queues.some((queue) => queue.writing || queue.pending.length) ? 3 : 2);
    if (readers.every((reader) => reader.readableEnded)) {
      closing = true;
      if (overflow) queues.forEach((_, index) => flushQueue(index));
      else for (const writer of writers) writer.end(() => writer.destroy());
    }
  };
  for (const reader of readers) {
    reader.on('error', error);
    reader.on('readable', schedule);
    reader.on('end', schedule);
    reader.on('close', () => { if (!disposed && !reader.readableEnded) error(new Error('upstream closed before EOF')); });
  }
  for (const [index, writer] of writers.entries()) {
    writer.on('error', error);
    writer.on('close', () => {
      if (!disposed && (overflow ? !queues[index].ending : !closing)) error(Object.assign(new Error('downstream closed early'), { code: 'EPIPE' }));
      if (--outputs === 0) done();
    });
  }
  schedule();
  return dispose;
}

function runArgvCapture(stages, context) {
  if (context.signal?.aborted) return Promise.resolve({ ok: false, code: 'EXEC_CANCELLED', message: 'invocation cancelled' });
  let topology;
  try { topology = prepareByteTopology(stages, context); }
  catch (error) { return Promise.resolve({ ok: false, code: error.code ?? 'KASH_MUX_ARITY', message: error.message }); }
  if (!Array.isArray(stages) || stages.length === 0 || stages.some((args, i) => !Array.isArray(args) || ((!topology?.kinds[i]) && (args.length === 0 || !args[0])) || args.some((arg) => typeof arg !== 'string' || arg.includes('\0')))) {
    return Promise.resolve({ ok: false, code: 'EXPR_INVALID', message: 'invalid process argv' });
  }
  const setups = context.setup ?? [];
  if (!Array.isArray(setups)) return Promise.resolve({ ok: false, code: 'EXPR_INVALID', message: 'invalid stage setup' });
  const capture = context.capture;
  if (capture !== undefined && (!capture || typeof capture !== 'object' || Array.isArray(capture) || stages.length !== 1 || topology || typeof capture.stdout !== 'boolean' || typeof capture.stderr !== 'boolean' || (!capture.stdout && !capture.stderr) || !Number.isSafeInteger(capture.stdoutLimit) || capture.stdoutLimit <= 0 || capture.stdoutLimit > 2147483647 || !Number.isSafeInteger(capture.stderrLimit) || capture.stderrLimit <= 0 || capture.stderrLimit > 2147483647 || (capture.stdout && (context.output || setups.some((setup) => setup.output))) || (capture.stderr && setups.some((setup) => setup.error || setup.errorMode)))) return Promise.resolve({ ok: false, code: 'EXPR_INVALID', message: 'invalid or conflicting capture policy' });
  const limit = context.captureLimit;
  if (!context.stream && capture === undefined && (!Number.isSafeInteger(limit) || limit <= 0)) return Promise.resolve({ ok: false, code: 'FEATURE_UNSUP', message: 'process capture limit is unavailable' });
  if (!Array.isArray(setups) || setups.some((setup) => setup.acceptExit !== undefined && (!Array.isArray(setup.acceptExit) || setup.acceptExit.some((status) => !Number.isInteger(status) || status < 1 || status > 255) || new Set(setup.acceptExit).size !== setup.acceptExit.length))) return Promise.resolve({ ok: false, code: 'EXPR_INVALID', message: 'invalid accepted exits' });
  const effectiveStatus = (result, i) => result.effectiveStatus ?? (result.signal ? 128 + result.signal : setups[i]?.acceptExit?.includes(result.status) ? 0 : result.status);
  const inputMode = context.inputMode ?? 'closed';
  const inputRoot = context.inputRoot ?? 0;
  if (!['closed', 'invocation'].includes(inputMode) || (inputMode === 'invocation' && (!Number.isSafeInteger(context.inputFD) || context.inputFD < 0 || !Number.isSafeInteger(inputRoot) || inputRoot < 0 || inputRoot >= stages.length || context.input || setups[inputRoot]?.input || (topology ? topology.kinds[inputRoot] || topology.inputs[inputRoot].some((edge) => !(topology.edges[edge][2] ?? 0)) : inputRoot !== 0)))) {
    return Promise.resolve({ ok: false, code: 'FEATURE_UNSUP', message: 'unsupported or conflicting invocation input' });
  }
  // Validate the borrowed descriptor before opening/truncating any output.
  if (inputMode === 'invocation') {
    try { fstatSync(context.inputFD); }
    catch { return Promise.resolve({ ok: false, code: 'HOST_FAIL', message: 'invalid invocation input descriptor' }); }
  }
  if (!Array.isArray(setups) || (setups.length !== 0 && setups.length !== stages.length) || setups.some((setup) => typeof setup.cwd !== 'string' || setup.cwd.includes('\0') || !Number.isSafeInteger(setup.timeoutMS) || setup.timeoutMS < 0 || !Array.isArray(setup.environment) || setup.environment.some((entry) => typeof entry !== 'string' || entry.includes('\0') || !/^[A-Za-z_][A-Za-z0-9_]*=/.test(entry)) || (setup.errorMode !== undefined && (!Number.isSafeInteger(setup.errorMode) || setup.errorMode < 0 || setup.errorMode > 3)) || (setup.errorMode === 1 && (typeof setup.error !== 'string' || setup.error.length === 0 || setup.error.includes('\0'))))) {
    return Promise.resolve({ ok: false, code: 'EXPR_INVALID', message: 'invalid stage setup' });
  }
  return new Promise((resolveRun, rejectRun) => {
    const captured = { stdout: [], stderr: [] }, capturedBytes = { stdout: 0, stderr: 0 };
    const retainCaptured = (name, chunk) => {
      capturedBytes[name] += chunk.length;
      if (capturedBytes[name] > capture[`${name}Limit`]) stop('CAPTURE_LIMIT', 'captured stream exceeded its byte limit');
      else if (failure === null) captured[name].push(chunk);
    };
    const childEnv = context.environmentExact ? {} : { ...process.env };
    for (const entry of context.environment ?? []) {
      const at = entry.indexOf('=');
      if (at > 0) childEnv[entry.slice(0, at)] = entry.slice(at + 1);
    }
    const configurations = stages.map((_, i) => {
      const setup = setups[i];
      const env = Object.assign(Object.create(null), setup?.environmentExact === true ? undefined : childEnv);
      for (const entry of setup?.environment ?? []) { const at = entry.indexOf('='); env[entry.slice(0, at)] = entry.slice(at + 1); }
      return { env, cwd: setup?.cwd || context.cwd || process.cwd(), timeoutMS: setup?.timeoutMS ?? 0 };
    });
    for (const { cwd } of configurations) {
      const message = processDirectoryFailure(cwd);
      if (message) { resolveRun({ ok: false, code: 'HOST_FAIL', message }); return; }
    }
    let executables;
    try {
      executables = stages.map((args, i) => topology?.kinds[i] && topology.kinds[i] !== 'each' ? null : argvExecutable(args[0], configurations[i].env, configurations[i].cwd));
    }
    catch { resolveRun({ ok: false, code: 'HOST_FAIL', message: 'cannot start process' }); return; }
    const argumentEdges = topology ? topology.edges.map((edge, index) => edge[2] > 0 ? index : -1).filter((edge) => edge >= 0) : [];
    const callableInputs = new Set(), callableOutputs = new Set();
    if (topology) for (let i = 0; i < topology.edges.length; i++) {
      const [from, to] = topology.edges[i];
      if (topology.kinds[to] === 'callable') callableInputs.add(i);
      if (topology.kinds[from] === 'callable') callableOutputs.add(i);
    }
    let pipes;
    const terminalOperators = topology ? topology.kinds.map((kind, node) => kind && !['emit', 'callable'].includes(kind) && !topology.outputs[node].length && (!setups[node].output || kind === 'copy') ? node : -1).filter((node) => node >= 0) : [];
    try { pipes = pipelinePipes(topology ? topology.edges.length + terminalOperators.length : stages.length - 1, callableInputs, callableOutputs); }
    catch { resolveRun({ ok: false, code: argumentEdges.length ? 'KASH_STREAM_OPERAND_UNSUPPORTED' : 'HOST_FAIL', message: 'cannot create pipeline pipes (POSIX mkfifo required)' }); return; }
    let operandFiles, relayExecutable, relayShell;
    try {
      if (argumentEdges.length) {
        relayExecutable = argvExecutable(existsSync('/usr/bin/dd') ? '/usr/bin/dd' : '/bin/dd', process.env);
        relayShell = argvExecutable('/bin/sh', process.env);
        operandFiles = streamOperandFifos(argumentEdges.length);
      }
    } catch {
      for (const pipe of pipes) for (const fd of [pipe.read, pipe.write, pipe.record]) if (fd !== undefined) closeSync(fd);
      disposePipelineWatches(pipes);
      resolveRun({ ok: false, code: 'KASH_STREAM_OPERAND_UNSUPPORTED', message: 'live stream operands require POSIX FIFO rendezvous support (mkfifo, sh, and dd)' });
      return;
    }
    let input, output;
    const stageInputs = [], stageRecordInputs = [], stageOutputs = [], stageErrors = [];
    try {
      // Input opens first: missing sources must not truncate destinations.
      if (context.input) input = openSync(context.input, 'r');
      if (topology) for (let i = 0; i < stages.length; i++) if (setups[i].input) {
        const fd = openSync(setups[i].input, 'r');
        stageInputs[i] = fd;
        if (topology.kinds[i] === 'callable') {
          const stats = fstatSync(fd);
          if (!stats.isFile()) {
            const recordFD = openSync(setups[i].input, fsConstants.O_RDONLY | fsConstants.O_NONBLOCK);
            stageRecordInputs[i] = recordFD;
            const recordStats = fstatSync(recordFD);
            if (stats.dev !== recordStats.dev || stats.ino !== recordStats.ino) throw new Error('callable input changed while opening its record reader');
          }
        }
      }
      if (context.output) output = openSync(context.output, context.append ? 'a' : 'w');
      if (topology) {
        for (let i = 0; i < stages.length; i++) if (setups[i].output) stageOutputs[i] = openSync(setups[i].output, fsConstants.O_WRONLY | fsConstants.O_CREAT | (setups[i].append ? fsConstants.O_APPEND : 0), 0o666);
        const truncate = stageOutputs.map((fd, i) => !setups[i].append && fstatSync(fd).isFile());
        for (let i = 0; i < stageOutputs.length; i++) if (truncate[i]) ftruncateSync(stageOutputs[i], 0);
      }
      for (let i = 0; i < stages.length; i++) if (setups[i]?.errorMode === 1) stageErrors[i] = openSync(setups[i].error, fsConstants.O_WRONLY | fsConstants.O_CREAT | (setups[i].errorAppend ? fsConstants.O_APPEND : 0), 0o666);
      const truncateErrors = stageErrors.map((fd, i) => !setups[i].errorAppend && fstatSync(fd).isFile());
      for (let i = 0; i < stageErrors.length; i++) if (truncateErrors[i]) ftruncateSync(stageErrors[i], 0);
    } catch {
      if (input !== undefined) closeSync(input);
      if (output !== undefined) closeSync(output);
      for (const fd of [...stageInputs, ...stageRecordInputs, ...stageOutputs, ...stageErrors]) if (fd !== undefined) closeSync(fd);
      for (const pipe of pipes) for (const fd of [pipe.read, pipe.write, pipe.record]) if (fd !== undefined) closeSync(fd);
      disposePipelineWatches(pipes);
      operandFiles?.dispose();
      resolveRun({ ok: false, code: 'HOST_FAIL', message: 'cannot open process redirection' });
      return;
    }
    const children = [];
    const operandStates = new Map(argumentEdges.map((edge) => [edge, { ready: false, done: false, anchor: undefined }]));
    const results = [];
    const liveStates = stages.map(() => 1);
    const chunks = [];
    let length = 0;
    let failure = null;
    let graphFailure = null;
    const operators = [];
    const operatorStreams = [];
    let publicationFailure = null;
    let stopCompletion = Promise.resolve();
    let finishing = false;
    const timers = [];
    let remaining = 0;
    let launched = false;
    const stop = (code, message) => {
      if (failure !== null || graphFailure !== null) return;
      failure = { ok: false, code, message };
      stopCompletion = Promise.all(children.map((child) => signalProcessTree(child, 'SIGKILL')));
      for (const dispose of operators) dispose();
      for (const stream of operatorStreams) stream.destroy();
      syncOutputReaders();
    };
    const stopGraph = (result) => {
      if (failure !== null || graphFailure !== null) return;
      graphFailure = result;
      stopCompletion = Promise.all(children.map((child) => signalProcessTree(child, 'SIGKILL')));
      for (const dispose of operators) if (!dispose.retain) dispose();
      for (const stream of operatorStreams) if (!stream.retainOnFailure) stream.destroy();
      syncOutputReaders();
    };
    const publish = (callback, chunk) => {
      if (failure !== null) return;
      try { callback(chunk); }
      catch (error) { publicationFailure = error; stop(error.code ?? 'HOST_FAIL', error.message); }
    };
    const receiveOutput = (chunk) => {
      if (context.stream) { publish(context.onStdout, chunk); return; }
      if (context.discardStdout) return;
      length += chunk.length;
      if (length > limit) stop('CAPTURE_LIMIT', 'command substitution exceeded capture limit');
      else if (failure === null) chunks.push(chunk);
    };
    const receiveStderr = (chunk) => publish(context.onStderr ?? ((bytes) => stderr.write(bytes)), chunk);
    const writeStdout = (chunk, _encoding, next) => {
      if (context.stdoutRoute) context.stdoutRoute(chunk, next);
      else { receiveOutput(chunk); next(); }
    };
    const writeStderr = (chunk, _encoding, next) => {
      if (context.stderrRoute) context.stderrRoute(chunk, next);
      else { receiveStderr(chunk); next(); }
    };
    const relayPort = (source, route) => {
      const relay = new Writable({ write(chunk, _encoding, next) { route(chunk, next); } });
      operatorStreams.push(relay);
      remaining++;
      relay.once('error', (error) => stop('HOST_FAIL', `cannot relay callable output: ${error.message}`));
      relay.once('close', () => { source.unpipe(relay); remaining--; finish(); });
      source.pipe(relay);
    };
    const cancelled = () => stop('EXEC_CANCELLED', 'invocation cancelled');
    context.signal?.addEventListener('abort', cancelled, { once: true });
    if (context.signal?.aborted) cancelled();
    if (context.timeoutMS > 0) timers.push(processDeadline(context.timeoutMS, () => stop('RECIPE_TIMEOUT', 'process timed out')));
    const finish = () => {
      if (!launched || remaining !== 0 || finishing) return;
      finishing = true;
      void stopCompletion.then(() => {
      finishing = false;
      if (remaining !== 0) return;
      for (const cancel of timers) cancel();
      if (topology && context.onSnapshot) publish(context.onSnapshot, { states: liveStates, edgeMetrics: topology.edgeMetrics });
      context.signal?.removeEventListener('abort', cancelled);
      try { operandFiles?.dispose(); } catch (error) { failure ??= { ok: false, code: 'HOST_FAIL', message: `cannot release stream operand: ${error.message}` }; }
      try { disposePipelineWatches(pipes); } catch (error) { failure ??= { ok: false, code: 'HOST_FAIL', message: `cannot release pipeline watches: ${error.message}` }; }
      if (publicationFailure !== null) { rejectRun(publicationFailure); return; }
      if (failure !== null) { resolveRun(failure); return; }
      let status = 0, signal = 0;
      for (const result of results) {
        if (result.status !== 0 || result.signal !== 0) { status = result.signal ? 128 + result.signal : result.status; signal = result.signal; }
      }
      if (graphFailure !== null) { status = graphFailure.signal ? 128 + graphFailure.signal : graphFailure.status; signal = graphFailure.signal; }
      // Let the portable evaluator classify exit failure before decoding output.
      let effective = 0, effectiveSignal = 0;
      for (let i = 0; i < results.length; i++) if (effectiveStatus(results[i], i)) { effective = effectiveStatus(results[i], i); effectiveSignal = results[i].signal; }
      if (graphFailure !== null) { effective = graphFailure.effectiveStatus ?? (graphFailure.signal ? 128 + graphFailure.signal : graphFailure.status); effectiveSignal = graphFailure.signal; }
      const terminal = { status, signal, effectiveStatus: effective, effectiveSignal, stages: results, stdout: '' };
      if (capture) {
        terminal.stdout = capture.stdout ? Buffer.concat(captured.stdout) : null;
        terminal.stderr = capture.stderr ? Buffer.concat(captured.stderr) : null;
        resolveRun({ ok: true, value: terminal }); return;
      }
      if (topology) terminal.edgeMetrics = topology.edgeMetrics;
      if (context.stream) { resolveRun({ ok: true, value: terminal }); return; }
      let output;
      try { output = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(Buffer.concat(chunks)); }
      catch { resolveRun({ ok: false, code: 'CAPTURE_ENCODING', message: 'command substitution output is not valid UTF-8' }); return; }
      terminal.stdout = output;
      resolveRun({ ok: true, value: terminal });
      });
    };
    try {
      for (let i = 0; i < stages.length && failure === null; i++) {
        if (topology?.kinds[i]) continue;
        const args = [...stages[i]];
        const configuration = configurations[i];
        const inputEdge = topology?.inputs[i].find((edge) => !(topology.edges[edge][2] ?? 0)), outputEdge = topology?.outputs[i][0];
        const operands = topology ? topology.inputs[i].filter((edge) => topology.edges[edge][2] > 0) : [];
        for (const edge of operands) args[topology.edges[edge][2]] = operandFiles.names[argumentEdges.indexOf(edge)];
        const defaultInput = i === inputRoot ? inputMode === 'invocation' ? context.inputFD : context.inheritedInput?.fd ?? 'ignore' : 'ignore';
        const childInput = topology ? inputEdge === undefined ? stageInputs[i] ?? defaultInput : pipes[inputEdge].read : i === 0 ? input ?? defaultInput : process.platform === 'win32' ? 'pipe' : pipes[i - 1].read;
        let childOutput = topology ? outputEdge === undefined ? stageOutputs[i] ?? 'pipe' : pipes[outputEdge].write : i === stages.length - 1 ? output ?? 'pipe' : process.platform === 'win32' ? 'pipe' : pipes[i].write;
        const outputTarget = outputEdge === undefined ? undefined : topology.edges[outputEdge][1];
        const targetKind = outputTarget === undefined ? '' : topology.kinds[outputTarget];
        const commandPipe = topology ? outputTarget !== undefined && targetKind !== 'out' && targetKind !== 'err' : i !== stages.length - 1;
        const mode = setups[i]?.errorMode ?? 0;
        let childError = 'pipe';
        let sharePipe = false;
        let readErrorAsStdout = false;
        if (mode === 1) childError = stageErrors[i];
        else if (mode === 2 || (mode === 3 && (commandPipe || childOutput === 'pipe'))) {
          if (childOutput === 'pipe' && process.platform !== 'win32') sharePipe = true;
          else childError = childOutput;
        } else if (mode === 3) readErrorAsStdout = true;
        let shared;
        if (sharePipe) {
          shared = pipelinePipes(1)[0];
          childOutput = shared.write;
          childError = shared.write;
        }
        const child = spawn(executables[i], args.slice(1), { argv0: args[0], shell: false, stdio: [childInput, childOutput, childError], env: configuration.env, cwd: configuration.cwd, detached: true });
        if (shared) closeSync(shared.write);
        children.push(child);
        child.once('exit', () => {
          for (const edge of operands) {
            const state = operandStates.get(edge);
            if (state.ready || state.done) continue;
            // A receiver may never open its operand. Wake a blocked transport
            // open, retaining this anchor only until its explicit ready byte.
            // Once closed, normal closed-reader/SIGPIPE propagation applies.
            try { state.anchor = openSync(operandFiles.names[argumentEdges.indexOf(edge)], fsConstants.O_RDWR | fsConstants.O_NONBLOCK); }
            catch (error) { stop('HOST_FAIL', `cannot close stream operand: ${error.message}`); }
          }
        });
        if (process.platform === 'win32' && i > 0) {
          const upstream = children[i - 1].stdout;
          const closeInput = () => {
            upstream.unpipe(child.stdin);
            upstream.destroy();
          };
          const inputError = (error) => {
            // Closing stdin is ordinary even while the consumer remains alive.
            // Close the upstream read end so the producer observes broken output.
            if (['EPIPE', 'ECONNRESET'].includes(error.code)) {
              closeInput();
              child.stdin.destroy();
              return;
            }
            stop('HOST_FAIL', `pipeline input failed: ${error.message}`);
          };
          child.stdin.on('error', inputError);
          child.stdin.once('close', () => { closeInput(); child.stdin.removeListener('error', inputError); });
          upstream.pipe(child.stdin);
        }
        remaining++;
        if (children.length === 1 && context.onStarted) publish(() => { context.processGroup = context.onStarted(); });
        track(child, context.processGroup, context.finalizing);
        const cancel = configuration.timeoutMS > 0 ? processDeadline(configuration.timeoutMS, () => stop('RECIPE_TIMEOUT', 'stage timed out')) : () => {};
        timers.push(cancel);
        child.once('exit', cancel);
        const liveStderr = mode === 0;
        if (child.stderr !== null && liveStderr) {
          if (!capture?.stderr && context.stderrRoute) relayPort(child.stderr, context.stderrRoute);
          else publishReader(child.stderr, (chunk) => { if (capture?.stderr) retainCaptured('stderr', chunk); else receiveStderr(chunk); }, () => failure !== null || context.signal?.aborted);
        }
        child.once('error', () => stop('HOST_FAIL', processDirectoryFailure(configuration.cwd) || 'cannot start process'));
        child.once('close', (status, signalName) => {
          results[i] = { status: status ?? 0, signal: osConstants.signals[signalName] ?? 0, outcome: 0 };
          results[i].effectiveStatus = effectiveStatus(results[i], i);
          liveStates[i] = results[i].effectiveStatus ? 5 : 4;
          if (topology && failure === null && graphFailure === null && results[i].effectiveStatus && (!topology.failurePolicy || results[i].signal)) {
            stopGraph(results[i]);
          }
          remaining--;
          finish();
        });
        const stdoutStream = shared ? new Socket({ fd: shared.read, readable: true, writable: false }) : child.stdout;
        if (shared) operatorStreams.push(stdoutStream);
        const receive = (chunk) => {
          if (capture?.stdout) { retainCaptured('stdout', chunk); return; }
          if (context.stream) { publish(context.onStdout, chunk); return; }
          if (context.discardStdout) return;
          length += chunk.length;
          if (length > limit) stop('CAPTURE_LIMIT', 'command substitution exceeded capture limit');
          else if (failure === null) chunks.push(chunk);
        };
        if (stdoutStream !== null) {
          if (!capture?.stdout && context.stdoutRoute) relayPort(stdoutStream, context.stdoutRoute);
          else if (context.stream) publishReader(stdoutStream, receive, () => failure !== null || context.signal?.aborted);
          else stdoutStream.on('data', receive);
        }
        if (readErrorAsStdout && child.stderr !== null) {
          if (!capture?.stdout && context.stdoutRoute) relayPort(child.stderr, context.stdoutRoute);
          else if (context.stream) publishReader(child.stderr, receive, () => failure !== null || context.signal?.aborted);
          else child.stderr.on('data', receive);
        }
        if (mode === 2 && childError === 'pipe' && child.stderr !== null) {
          if (!capture?.stdout && context.stdoutRoute) relayPort(child.stderr, context.stdoutRoute);
          else if (context.stream) publishReader(child.stderr, receive, () => failure !== null || context.signal?.aborted);
          else child.stderr.on('data', receive);
        }
      }
      // Named FIFOs need a real open rendezvous. A fixed POSIX helper opens the
      // output, acknowledges it on fd 4, then becomes dd. No user command or
      // stream data is parsed by this shell: paths are separate quoted argv.
      // The acknowledgement also makes a never-opened operand cancellable
      // without timing guesses or a permanent anchor that suppresses EOF.
      // ponytail: one owned POSIX relay per argument; replace with an anonymous
      // pipe binding if Node gains a supported pipe()/FD-transfer API.
      if (failure === null) for (let slot = 0; slot < argumentEdges.length; slot++) {
        const edge = argumentEdges[slot];
        const state = operandStates.get(edge);
        const relay = spawn(relayShell, ['-c', 'exec 3>"$1"; printf r >&4; exec "$2" bs=16384 >&3', 'kame-stream', operandFiles.names[slot], relayExecutable], { shell: false, stdio: [pipes[edge].read, 'ignore', 'ignore', 'ignore', 'pipe'], env: { PATH: '/usr/bin:/bin', LC_ALL: 'C' }, detached: true });
        children.push(relay); remaining++;
        track(relay, context.processGroup, context.finalizing);
        const readyStream = relay.stdio?.[4];
        readyStream?.once('data', () => {
          state.ready = true;
          if (state.anchor !== undefined) { closeSync(state.anchor); state.anchor = undefined; }
          readyStream.destroy();
        });
        readyStream?.on('error', (error) => stop('HOST_FAIL', `stream operand handshake failed: ${error.message}`));
        relay.once('error', () => stop('HOST_FAIL', 'cannot start stream operand relay'));
        relay.once('close', (status, signalName) => {
          state.done = true;
          if (state.anchor !== undefined) { closeSync(state.anchor); state.anchor = undefined; }
          const result = { status: status ?? 0, signal: osConstants.signals[signalName] ?? 0, outcome: 0 };
          if (result.status || result.signal) stopGraph(result);
          remaining--; finish();
        });
      }
      if (topology && failure === null) for (let i = 0; i < stages.length; i++) if (topology.kinds[i]) {
        let workerResult = { status: 0, signal: 0, outcome: 0, effectiveStatus: 0 };
        const worker = (record, writer, next) => {
          if (failure !== null || graphFailure !== null) return;
          const args = stages[i], configuration = configurations[i];
          const child = spawn(executables[i], args.slice(1), { argv0: args[0], shell: false, stdio: ['pipe', 'pipe', 'pipe'], env: configuration.env, cwd: configuration.cwd, detached: true });
          children.push(child); remaining++;
          track(child, context.processGroup, context.finalizing);
          let writing = false, closed = false;
          const advance = () => { if (closed && !writing) next(); };
          child.stdout.on('data', (chunk) => {
            child.stdout.pause(); writing = true; liveStates[i] = 3;
            writer.write(chunk, (cause) => {
              writing = false;
              if (cause) stop('HOST_FAIL', 'per-record worker output failed');
              else { metricWrite(topology.edgeMetrics[topology.outputs[i][0]], chunk.length); liveStates[i] = 1; child.stdout.resume(); advance(); }
            });
          });
          if (context.stderrRoute) relayPort(child.stderr, context.stderrRoute);
          else publishReader(child.stderr, receiveStderr, () => failure !== null || context.signal?.aborted);
          child.stdin.on('error', () => stop('HOST_FAIL', 'per-record worker input failed'));
          child.stdout.on('error', () => stop('HOST_FAIL', 'per-record worker output failed'));
          child.once('error', () => stop('HOST_FAIL', 'cannot start per-record worker'));
          // Do not accumulate completed ChildProcess handles or detached descendants.
          child.once('exit', () => { void signalProcessTree(child, 'SIGKILL'); });
          child.once('close', (status, signalName) => {
            const result = { status: status ?? 0, signal: osConstants.signals[signalName] ?? 0, outcome: 0 };
            const effective = effectiveStatus(result, i);
            if (result.status || result.signal) workerResult = { ...result, effectiveStatus: effective || workerResult.effectiveStatus };
            if (effective && (!topology.failurePolicy || result.signal)) { results[i] = workerResult; liveStates[i] = 5; stopGraph(workerResult); }
            children.splice(children.indexOf(child), 1);
            closed = true; remaining--; advance(); finish();
          });
          child.stdin.end(record);
        };
        if (topology.kinds[i] === 'each' && configurations[i].timeoutMS > 0) timers.push(processDeadline(configurations[i].timeoutMS, () => { if (liveStates[i] < 4) stop('RECIPE_TIMEOUT', 'worker stage timed out'); }));
        const failMux = (code, message) => {
          liveStates[i] = 5;
          if (Number.isInteger(code)) {
            results[i] = { status: code, signal: 0, outcome: 0 };
            stopGraph(results[i]);
            return;
          }
          if (code === 'RECIPE_FAIL') {
            results[i] = { status: 141, signal: osConstants.signals.SIGPIPE, outcome: 0 };
            stopGraph(results[i]);
          } else stop(code, message);
        };
        const outputEdges = [...topology.outputs[i]];
        if (terminalOperators.includes(i)) {
          const edge = topology.edges.length + terminalOperators.indexOf(i);
          outputEdges.push(edge);
          const reader = new Socket({ fd: pipes[edge].read, readable: true, writable: false });
          pipes[edge].read = undefined;
          reader.retainOnFailure = topology.kinds[i] === 'copy';
          operatorStreams.push(reader);
          // Join presentation EOF too: the writer may close before this reader
          // has delivered its last bytes to capture or the public output queue.
          remaining++;
          reader.on('error', (error) => failMux('HOST_FAIL', error.message));
          reader.once('close', () => { remaining--; finish(); });
          const errorPort = topology.kinds[i] === 'err';
          const receive = errorPort ? receiveStderr : receiveOutput;
          const route = errorPort ? context.stderrRoute : context.stdoutRoute;
          if (route) relayPort(reader, route);
          else if (context.stream) publishReader(reader, receive, () => failure !== null || context.signal?.aborted);
          else reader.on('data', receive);
        }
        const readers = ['emit', 'callable'].includes(topology.kinds[i]) ? [] : topology.inputs[i].map((edge) => {
          const reader = new Socket({ fd: pipes[edge].read, readable: true, writable: false });
          pipes[edge].read = undefined;
          reader.retainOnFailure = topology.kinds[i] === 'copy';
          operatorStreams.push(reader);
          reader.on('error', (error) => failMux(['EPIPE', 'ECONNRESET'].includes(error.code) ? 'RECIPE_FAIL' : 'HOST_FAIL', error.message));
          return reader;
        });
        const writers = [...(setups[i].output ? [(() => {
          const writer = createWriteStream('', { fd: stageOutputs[i], autoClose: true });
          stageOutputs[i] = undefined;
          writer.retainOnFailure = topology.kinds[i] === 'copy';
          operatorStreams.push(writer);
          return writer;
        })()] : []), ...outputEdges.map((edge) => {
          const writer = new Socket({ fd: pipes[edge].write, readable: false, writable: true });
          pipes[edge].write = undefined;
          writer.retainOnFailure = topology.kinds[i] === 'copy';
          operatorStreams.push(writer);
          return writer;
        })];
        const done = () => {
          results[i] ??= workerResult;
          if (liveStates[i] !== 5) liveStates[i] = failure !== null || graphFailure !== null || results[i].outcome === 2 ? 6 : 4;
          if (effectiveStatus(results[i], i)) liveStates[i] = 5;
          remaining--;
          finish();
        };
        if (topology.kinds[i] === 'emit') {
          if (!writers.length) {
            const sink = new Writable({ write: writeStdout });
            operatorStreams.push(sink);
            writers.push(sink);
          }
          for (const edge of topology.inputs[i]) {
            closeSync(pipes[edge].read);
            pipes[edge].read = undefined;
          }
          if (children.length === 0 && topology.kinds.findIndex(kind => ['emit', 'callable'].includes(kind)) === i && context.onStarted) publish(context.onStarted);
          const setup = setups[i];
          const edge = topology.outputs[i][0];
          const outputTarget = edge === undefined ? undefined : topology.edges[edge][1];
          const pipesToCommand = outputTarget !== undefined && !['out', 'err'].includes(topology.kinds[outputTarget]);
          let sink = writers[0];
          if (setup.emitError && setup.errorMode !== 2 && !(setup.errorMode === 3 && (pipesToCommand || !setup.output))) {
            if (setup.errorMode === 1) {
              sink = createWriteStream('', { fd: stageErrors[i], autoClose: true });
              stageErrors[i] = undefined;
            } else {
              sink = new Writable({ write: setup.errorMode === 3 ? writeStdout : writeStderr });
            }
            operatorStreams.push(sink);
            writers.push(sink);
          }
          const data = Buffer.from(setup.emit, 'base64');
          let pendingWriters = writers.length;
          for (const writer of writers) {
            writer.on('error', (error) => {
              if (!['EPIPE', 'ECONNRESET'].includes(error.code)) failMux('HOST_FAIL', error.message);
            });
            writer.once('close', () => { if (--pendingWriters === 0) done(); });
            writer.end(writer === sink ? data : undefined, (error) => {
              if (!error && edge !== undefined && writer === sink && writer === writers[0]) metricWrite(topology.edgeMetrics[edge], data.length);
              writer.destroy();
            });
          }
        } else if (topology.kinds[i] === 'callable') {
          if (!context.callableStages) throw new Error('callable stage host is unavailable');
          const sink = writers[0] ?? new Writable({ write: writeStdout });
          const setup = setups[i];
          const edge = topology.outputs[i][0];
          const target = edge === undefined ? undefined : topology.edges[edge][1];
          const pipesToCommand = target !== undefined && !['out', 'err'].includes(topology.kinds[target]);
          let stderrSink = sink;
          if (setup.errorMode === 1) {
            stderrSink = createWriteStream('', { fd: stageErrors[i], autoClose: true });
            stageErrors[i] = undefined;
          } else if (setup.errorMode !== 2 && !(setup.errorMode === 3 && (pipesToCommand || !setup.output))) {
            stderrSink = new Writable({ write: setup.errorMode === 3 ? writeStdout : writeStderr });
          }
          const inputEdge = pipes[topology.inputs[i][0]];
          const fileInput = stageInputs[i] !== undefined;
          let input = i === inputRoot ? context.inheritedInput : undefined;
          const ownsInput = fileInput || Boolean(inputEdge);
          if (fileInput) {
            const fd = stageInputs[i];
            input = { fd, recordFD: stageRecordInputs[i] ?? fd };
            stageInputs[i] = stageRecordInputs[i] = undefined;
          } else if (inputEdge) {
            const metric = topology.edgeMetrics[topology.inputs[i][0]];
            input = { fd: inputEdge.read, recordFD: inputEdge.record, measure: (bytes) => {
              if (metric?.[0] === 2) metricAdd(metric, 1, bytes);
            } };
            inputEdge.read = inputEdge.record = undefined;
          }
          const ports = callableStagePorts(input, ownsInput, sink, stderrSink, pipes[edge]?.watchPath, (result) => {
            results[i] = result;
            if (result.outcome === 2) liveStates[i] = 6;
            if (effectiveStatus(result, i) && (!topology.failurePolicy || result.signal)) stopGraph(result);
            done();
          }, (op, bytes) => {
            if (op === 'stdout') metricWrite(topology.edgeMetrics[edge], bytes);
          });
          context.callableStages.set(i, ports);
          operators.push(() => ports.close({ status: 0, signal: 0, outcome: 2 }));
          if (configurations[i].timeoutMS > 0) timers.push(processDeadline(configurations[i].timeoutMS, () => {
            if (!ports.ended) stop('RECIPE_TIMEOUT', 'callable stage timed out');
          }));
          if (children.length === 0 && topology.kinds.findIndex(kind => ['emit', 'callable'].includes(kind)) === i && context.onStarted) publish(context.onStarted);
        } else {
          operators.push(startByteMux(readers, writers, failMux, done, topology.kinds[i], topology.framed[i], (node, raw) => context.streamItem(node < 0 ? -1 : i, raw), topology.buffers[i], topology.overflows[i], topology.bufferItems[i], { inputs: topology.inputs[i].map((edge) => topology.edgeMetrics[edge]), outputs: outputEdges.map((edge) => topology.edgeMetrics[edge]) }, (state) => { if (!results[i] && liveStates[i] !== 5) liveStates[i] = state; }, topology.orders[i], worker));
        }
        remaining++;
      }
    } catch { stop('HOST_FAIL', 'cannot start process'); }
    finally {
      for (const fd of [input, output, ...stageInputs, ...stageRecordInputs, ...stageOutputs, ...stageErrors]) {
        if (fd !== undefined) { try { closeSync(fd); } catch { stop('HOST_FAIL', 'cannot close redirection'); } }
      }
      for (const pipe of pipes) for (const fd of [pipe.read, pipe.write, pipe.record]) {
        if (fd === undefined) continue;
        try { closeSync(fd); } catch { stop('HOST_FAIL', 'cannot close pipeline pipe'); }
      }
    }
    launched = true;
    context.graphReady?.();
    if (topology && context.onSnapshot && failure === null) {
      const snapshot = () => publish(context.onSnapshot, { states: [...liveStates], edgeMetrics: topology.edgeMetrics });
      snapshot();
      const timer = setInterval(snapshot, 100);
      timers.push(() => clearInterval(timer));
    }
    finish();
  });
}

// Node's 'pipe' stdio uses socketpairs on Unix; unread bytes on an early close
// can turn SIGPIPE into ECONNRESET/exit 1. Pass real blocking FIFO descriptors to
// the children instead. mkfifo is a POSIX host utility, never a user shell.
function streamOperandFifos(count) {
  const directory = mkdtempSync(join(tmpdir(), 'kame-operands-'));
  const names = Array.from({ length: count }, (_, index) => join(directory, String(index)));
  const dispose = () => {
    for (const name of names) { try { unlinkSync(name); } catch (error) { if (error.code !== 'ENOENT') throw error; } }
    try { rmdirSync(directory); } catch (error) { if (error.code !== 'ENOENT') throw error; }
  };
  try {
    const utility = existsSync('/usr/bin/mkfifo') ? '/usr/bin/mkfifo' : '/bin/mkfifo';
    const result = spawnSync(utility, names, { shell: false, stdio: 'ignore', timeout: 1000, killSignal: 'SIGKILL' });
    if (result.error || result.status !== 0 || names.some((name) => !statSync(name).isFIFO())) throw new Error('FIFO operands unavailable');
    return { names, dispose };
  } catch (error) { dispose(); throw error; }
}

function pipelinePipes(count, callableInputs, callableOutputs) {
  if (count === 0) return [];
  if (process.platform === 'win32') return [];
  const directory = mkdtempSync(join(tmpdir(), 'kame-pipes-'));
  const names = Array.from({ length: count }, (_, index) => join(directory, String(index)));
  const pipes = [];
  try {
    const utility = existsSync('/usr/bin/mkfifo') ? '/usr/bin/mkfifo' : '/bin/mkfifo';
    const result = spawnSync(utility, names, { shell: false, stdio: 'ignore', timeout: 1000, killSignal: 'SIGKILL' });
    if (result.error || result.status !== 0) throw new Error('mkfifo unavailable');
    for (const [index, name] of names.entries()) {
      // The temporary RDWR anchor lets both blocking endpoints open without
      // deadlock. It is closed before launch so only actual writers govern EOF.
      const anchor = openSync(name, fsConstants.O_RDWR);
      let read, write, record;
      try {
        read = openSync(name, fsConstants.O_RDONLY);
        write = openSync(name, fsConstants.O_WRONLY);
        if (callableInputs?.has(index)) record = openSync(name, fsConstants.O_RDONLY | fsConstants.O_NONBLOCK);
        pipes.push({ read, write, record, watchPath: callableOutputs?.has(index) ? name : undefined });
      } catch (error) {
        for (const fd of [read, write, record]) if (fd !== undefined) closeSync(fd);
        throw error;
      }
      finally { closeSync(anchor); }
    }
    // Open descriptors survive unlinking. Only paths used by callable output
    // watches stay named until the graph joins.
    for (const [index, name] of names.entries()) if (!callableOutputs?.has(index)) unlinkSync(name);
    if (!callableOutputs?.size) rmdirSync(directory);
  } catch (error) {
    for (const pipe of pipes) for (const fd of [pipe.read, pipe.write, pipe.record]) if (fd !== undefined) closeSync(fd);
    rmSync(directory, { recursive: true, force: true });
    throw error;
  }
  return pipes;
}

function disposePipelineWatches(pipes) {
  const watched = pipes.find((pipe) => pipe.watchPath);
  if (watched) rmSync(dirname(watched.watchPath), { recursive: true, force: true });
}

// Node/libuv can silently invoke /bin/sh for ENOEXEC even with shell:false.
// Reject unrecognized files instead of treating ordinary text as shell code.
// ponytail: format preflight is not an OS sandbox or an atomic exec guarantee.
function argvExecutable(name, childEnv, cwd = process.cwd()) {
  if (process.platform === 'win32') return name;
  const candidates = name.includes('/') ? [resolve(cwd, name)] : (childEnv.PATH ?? '/bin:/usr/bin').split(':').map((part) => resolve(cwd, part || '.', name));
  for (const candidate of candidates) {
    let fd;
    try {
      accessSync(candidate, fsConstants.X_OK);
      fd = openSync(candidate, 'r');
      const header = Buffer.alloc(4);
      if (readSync(fd, header, 0, 4, 0) < 2) throw new Error('invalid executable');
      const magic = header.readUInt32BE(0);
      if (header.subarray(0, 2).toString() === '#!' || header.subarray(0, 2).toString() === 'MZ' || magic === 0x7f454c46 || [0xfeedface, 0xfeedfacf, 0xcefaedfe, 0xcffaedfe, 0xcafebabe].includes(magic)) return candidate;
      // ENOEXEC terminates PATH search, as in the native direct-exec host.
      throw Object.assign(new Error('unrecognized executable format'), { code: 'ENOEXEC' });
    } catch (error) {
      if (!['ENOENT', 'ENOTDIR', 'EACCES'].includes(error.code)) throw error;
    } finally {
      if (fd !== undefined) closeSync(fd);
    }
  }
  throw new Error('executable unavailable');
}

// runProcess runs a recipe on the host, streaming stdout/stderr back to the
// engine as process events. It honors --timeout (killing an overrunning child)
// and --retry (rerunning a failed attempt) before reporting a terminal status.
// The terminal report carries the wait status and captured output so the engine
// reconstructs the native completion value and failure cause.
async function runProcess(module, instance, script, context, request, rawRequest) {
  let attempt = 0;
  for (;;) {
    const outcome = await runProcessAttempt(module, instance, script, context, request, rawRequest);
    if (outcome.ok) {
      module.processTerminal(instance, 0, 0, 0, outcome.stdout, outcome.stderr, '', '', request);
      return;
    }
    if (outcome.retryable && attempt < context.retryCount) {
      attempt++;
      continue;
    }
    module.processTerminal(instance, outcome.outcome, outcome.status, outcome.signal, outcome.stdout, outcome.stderr, outcome.code, outcome.message, request);
    return;
  }
}

function runProcessAttempt(module, instance, script, context, request, rawRequest) {
  const retain = module.exports.kame_wasm_process_retain_limit(instance, request ?? 0n);
  if (retain === 0xffffffff) throw new Error('process retention budget unavailable');
  const cwd = context.cwd ?? process.cwd();
  const directoryFailure = processDirectoryFailure(cwd);
  if (directoryFailure) return Promise.resolve({ ok: false, outcome: 3, status: 0, signal: 0, code: 'HOST_FAIL', message: directoryFailure, stdout: Buffer.alloc(0), stderr: Buffer.alloc(0), retryable: false });
  return new Promise((resolveAttempt, rejectAttempt) => {
    const shell = context.shell.length !== 0 ? context.shell : defaultShell();
    const childEnv = context.environmentExact ? {} : { ...process.env };
    for (const entry of context.environment) {
      const at = entry.indexOf('=');
      if (at > 0) childEnv[entry.slice(0, at)] = entry.slice(at + 1);
    }
    const child = spawn(shell[0], [...shell.slice(1), script], { stdio: ['ignore', 'pipe', 'pipe'], env: childEnv, cwd, detached: true });
    track(child, undefined, context.finalizing);
    const out = [];
    const err = [];
    let outLength = 0;
    let errLength = 0;
    let failure = null;
    let publicationFailure = null;
    let timedOut = false;
    let timer = null;
    let killCompletion = Promise.resolve();
    const terminate = () => { killCompletion = Promise.resolve(signalProcessTree(child, 'SIGKILL')); };
    if (context.timeoutMS > 0) {
      timer = setTimeout(() => { timedOut = true; terminate(); syncOutputReaders(); }, context.timeoutMS);
    }
    const cancelled = () => { terminate(); syncOutputReaders(); };
    const publish = (callback) => {
      if (publicationFailure !== null) return;
      try { callback(); }
      catch (error) { publicationFailure = error; cancelled(); }
    };
    context.signal?.addEventListener('abort', cancelled, { once: true });
    if (context.signal?.aborted) cancelled();
    publishReader(child.stdout, (chunk) => publish(() => {
      const kept = Math.min(chunk.length, retain + 1 - outLength);
      if (kept > 0) { out.push(Buffer.from(chunk.subarray(0, kept))); outLength += kept; }
      module.processStream(instance, false, chunk, request);
      module.drainEvents(instance, context);
    }), () => publicationFailure !== null || timedOut || context.signal?.aborted);
    publishReader(child.stderr, (chunk) => publish(() => {
      const kept = Math.min(chunk.length, retain + 1 - errLength);
      if (kept > 0) { err.push(Buffer.from(chunk.subarray(0, kept))); errLength += kept; }
      module.processStream(instance, true, chunk, request);
      module.drainEvents(instance, context);
    }), () => publicationFailure !== null || timedOut || context.signal?.aborted);
    child.once('error', (error) => { failure = error; });
    child.once('close', async (code, signalName) => {
      if (timer !== null) clearTimeout(timer);
      await killCompletion;
      context.signal?.removeEventListener('abort', cancelled);
      if (publicationFailure !== null) { rejectAttempt(publicationFailure); return; }
      const stdout = Buffer.concat(out);
      const stderr = Buffer.concat(err);
      let status = 0;
      let signal = 0;
      if (code !== null) status = code;
      if (signalName !== null) signal = osConstants.signals[signalName] ?? 0;
      if (context.signal?.aborted) resolveAttempt({ ok: false, outcome: 2, status: 0, signal, code: 'EXEC_CANCELLED', message: 'invocation cancelled', stdout, stderr, retryable: false });
      else if (timedOut) resolveAttempt({ ok: false, outcome: 1, status: 0, signal, code: 'RECIPE_TIMEOUT', message: 'recipe timed out', stdout, stderr, retryable: false });
      else if (failure !== null) resolveAttempt({ ok: false, outcome: 3, status: 0, signal: 0, code: 'HOST_FAIL', message: failure.message, stdout, stderr, retryable: false });
      else if (status !== 0 || signal !== 0) resolveAttempt({ ok: false, outcome: 0, status, signal, code: 'RECIPE_FAIL', message: `process exited with status ${status}`, stdout, stderr, retryable: true });
      else resolveAttempt({ ok: true, stdout, stderr });
    });
    publish(() => {
      module.processStarted(instance, request);
      const group = module.startedProcessGroup(instance, context, rawRequest);
      trackProcessGroup(child, group);
    });
  });
}

function effectiveGrants(inv) {
  const explicit = inv.grants ?? [];
  if (inv.noDefaultGrants || inv.explicitGrantsOnly) return explicit;
  const cwd = process.cwd();
  const defaults = [{ capability: 'read', names: [cwd] }, { capability: 'write', names: [cwd] }, { capability: 'run', names: [] }];
  if (inv.inputs?.[0]?.lang === 'kash') defaults.push({ capability: 'env', names: [] });
  return [...explicit, ...defaults.filter(({ capability }) => !explicit.some((grant) => grant.capability === capability))];
}

function contextFor(inv) {
  const portableGrants = effectiveGrants(inv);
  const grants = { read: false, write: false, run: false, env: false };
  for (const { capability } of portableGrants) grants[capability] = true;
  return {
    // Match native data-input policy without initializing process.stdin and
    // allowing libuv to change shared descriptor flags or read ahead.
    inputFD: inv.name === 'run' && !isatty(0) && !(inv.inputs ?? []).some((input) => input.kind === 'stdin') ? 0 : undefined,
    portableGrants,
    toolCache: new Map(),
    grants,
    runRoots: grants.run ? capabilityRoots(portableGrants, 'run') : null,
    readRoots: capabilityRoots(portableGrants, 'read'),
    writeRoots: capabilityRoots(portableGrants, 'write'),
    shell: inv.shell ?? [],
    environment: inv.environment ?? [],
    json: inv.json === true,
    jobs: inv.jobs ?? 1,
    timeoutMS: inv.timeoutMS ?? 0,
    // Requested input to the portable program; recordCaptureLimit replaces it
    // with the effective value once compilation succeeds.
    captureLimit: inv.captureLimit ?? 0,
    retryCount: inv.retryCount ?? 0,
    logLimit: inv.logLimit ?? 0,
  };
}

function capabilityRoots(portableGrants, capability) {
  const grants = portableGrants.filter((grant) => grant.capability === capability);
  if (grants.some((grant) => grant.names.length === 0)) return null;
  return grants.flatMap((grant) => grant.names.map((name) => resolve(name)));
}

function pathGranted(name, roots) {
  return roots == null || roots.some((root) => name === root || name.startsWith(root.endsWith('/') ? root : `${root}/`));
}

function applyDirectory(inv) {
  if (inv.directory && inv.directory !== '.') {
    try {
      process.chdir(inv.directory);
    } catch (error) {
      throw Object.assign(new Error(`cannot use working directory: ${inv.directory}`), { code: 'FS_ERR' });
    }
  }
}

async function discoverSource(inv) {
  if (inv.command) return { name: inv.sourceName ?? '<command>', text: inv.command };
  if (inv.file) {
    try {
      const bytes = await readFile(inv.file);
      return { name: inv.sourceName ?? inv.file, text: bytes.toString('utf8'), bytes };
    } catch (error) {
      throw Object.assign(new Error(`cannot read file: ${error.message}`), { code: 'FS_ERR' });
    }
  }
  for (const candidate of BUILD_SOURCE_CANDIDATES) {
    if (existsSync(candidate)) {
      const bytes = await readFile(candidate);
      return { name: candidate, text: bytes.toString('utf8'), bytes };
    }
  }
  return null;
}

function usageError(code, message) {
  diagnostic(code, message);
  return 2;
}

function featureUnsupported(what) {
  diagnostic('FEATURE_UNSUP', `${what} requires a later stage`);
  return 1;
}

function failure(code, message) {
  diagnostic(code, message);
  return 1;
}

async function runParse(module, inv) {
  let name = '<stdin>';
  let text = '';
  if (inv.inputs[0].kind === 'command') {
    name = '<command:1>';
    text = inv.inputs[0].value;
  } else if (inv.file) {
    try {
      text = await readFile(inv.file, 'utf8');
    } catch (error) {
      return failure('FS_ERR', `cannot read source: ${inv.file}`);
    }
    name = isAbsolute(inv.file) || inv.directory === '.' ? inv.file : `${inv.directory}/${inv.file}`;
  } else {
    text = await readStdin();
  }
  const bytes = await module.parse(inv.lang === 'km' && inv.file ? 'km-file' : inv.lang, name, text);
  const document = JSON.parse(new TextDecoder().decode(bytes));
  if (document.diagnostics?.some((entry) => entry.severity === 'error')) {
    primarySource = { name, text };
    throw Object.assign(new Error('source has errors'), { diagnostics: document.diagnostics.map((entry) => ({ code: entry.code, severity: entry.severity, message: entry.message, source: name, span: entry.span })) });
  }
  if (!inv.check) writeReport(`parse ${name} · ${inv.lang}`, bytes);
  return 0;
}

async function runSession(module, inv, sourceDirectory) {
  const fragments = [];
  const selection = { defines: [...inv.defines, ...inv.parameters], environment: [...Object.entries(process.env).map(([name, value]) => `${name}=${value}`), ...inv.environment], parts: [], discoveries: [] };
  const declarationScans = new Map();
  for (let i = 0; i < inv.inputs.length; i++) {
    const input = inv.inputs[i];
    selection.hostContext = { ...contextFor(inv), declarationScans };
    let name = `<command:${i + 1}>`, text = input.value;
    let sourceBytes = null;
    const fileBacked = input.kind === 'file' || input.kind === 'discover';
    if (input.kind === 'discover') {
      const source = await discoverSource({});
      if (source === null) return failure('BUILD_NO_SOURCE', BUILD_NO_SOURCE_MESSAGE);
      name = normalize(join(inv.directory || '.', source.name));
      text = source.text;
      sourceBytes = source.bytes ?? null;
    } else if (input.kind === 'file') {
      name = isAbsolute(input.value) ? normalize(input.value) : normalize(join(inv.directory || '.', input.value));
      try { sourceBytes = await readFile(resolve(sourceDirectory, name)); text = sourceBytes.toString('utf8'); }
      catch { return failure('FS_ERR', `cannot read source: ${input.value}`); }
    } else if (input.kind === 'stdin') { name = '<stdin>'; text = await readStdin(); }
    sourceTexts.set(name, text);
    if (input.lang === 'km' || input.lang === 'kash') {
      const parts = await expandSessionIncludes(module, sourceDirectory, name, text, input.lang, [], fileBacked, true, selection, [], sourceBytes);
      // Older parsers collapsed both flags; only lift the inferred restriction.
      if (i === 0 && input.lang === 'km' && selection.ruleWork && inv.explicitGrantsOnly === false) inv.noDefaultGrants = false;
      for (let j = 0; j < parts.length; j++) fragments.push({ ...parts[j], entries: j + 1 === parts.length ? input.entries : [], inline: fileBacked && j + 1 === parts.length ? 0 : 1, skipStatements: input.entries.length ? 1 : 0 });
    } else fragments.push({ name, text, ...(fileBacked ? { sourceDirectory: dirname(resolve(sourceDirectory, name)) } : {}), lang: input.lang, entries: input.entries, inline: fileBacked ? 0 : 1, comment: inv.comment, defines: inv.defines, check: inv.check ? 1 : 0 });
  }
  resetProgress();
  buildStartedAt = performance.now();
  return module.runSession(fragments, inv, { ...contextFor(inv), declarationScans, compositionDiscoveries: selection.discoveries });
}

async function discoverBuildSource(module, inv, sourceDirectory, watchedSources = null, declarationState = undefined) {
  if (watchedSources && inv.file) watchedSources.add(resolve(inv.file));
  if (watchedSources && !inv.file && !inv.command) {
    const candidates = BUILD_SOURCE_CANDIDATES;
    for (const candidate of candidates) {
      const path = resolve(process.cwd(), candidate);
      watchedSources.add(path);
      if (existsSync(path)) break;
    }
  }
  const source = await discoverSource(inv);
  if (source === null) return null;
  const name = inv.sourceName ?? (inv.command ? source.name : isAbsolute(source.name) ? normalize(source.name) : normalize(join(inv.directory || '.', source.name)));
  watchedSources?.add(resolve(sourceDirectory, name));
  const environment = [...Object.entries(process.env).map(([name, value]) => `${name}=${value}`), ...inv.environment];
  const hostContext = { ...contextFor(inv), declarationScans: new Map() };
  const selection = { defines: [...inv.defines, ...inv.parameters], environment, parts: [], watchedSources, hostContext, discoveries: [], declarationState };
  const compiled = await expandSessionIncludes(module, sourceDirectory, name, source.text, 'km', [], !inv.command, true, selection, [], source.bytes ?? null);
  compiled.defines = inv.defines;
  compiled.parameters = inv.parameters;
  compiled.toolOverrides = inv.toolOverrides;
  compiled.force = inv.force ? 1 : 0;
  compiled.environment = environment;
  compiled.compositionDiscoveries = selection.discoveries;
  compiled.declarationScans = hostContext.declarationScans;
  compiled.declarationSources = new Map();
  // Tools has a command operand; list has a search query, not a build root.
  // Neither should normalize operands or implicitly select default.
  const catalogue = inv.name === 'tools' || inv.name === 'list';
  const targets = catalogue ? inv.targets : await module.targetOperands(compiled, inv.targets, name, { ...contextFor(inv), declarationState });
  if (!catalogue && targets.length === 0) throw Object.assign(new Error('no target was requested and no default target is defined'), { code: 'TGT_NO_DEFAULT' });
  return { name, text: source.text, compiled, targets };
}

// Syntax and byte spans come from the portable parser, not a second JS grammar.
async function expandSessionIncludes(module, sourceDirectory, name, text, lang, active = [], fileBacked = true, validate = true, selection = { defines: [], environment: [], parts: [] }, includes = [], sourceBytes = null) {
  const identity = resolve(sourceDirectory, name);
  selection.watchedSources?.add(identity);
  if (!selection.context) sourceTexts.set(name, text);
  if (active.includes(identity)) throw Object.assign(new Error(`include cycle: ${name}`), { code: 'DEP_CYCLE' });
  const parseLang = lang === 'km' && fileBacked ? 'composition:km-file' : `composition:${lang}`;
  const document = JSON.parse(new TextDecoder().decode(await module.parse(parseLang, name, text)));
  const invalid = document.diagnostics.find((item) => item.severity === 'error');
  if (invalid) {
    if (!selection.context) primarySource = { name, text };
    throw Object.assign(new Error(invalid.message), { code: invalid.code, span: invalid.span, diagnostics: document.diagnostics.filter((item) => item.severity === 'error').map((item) => ({ ...item, source: name, ...(includes.length ? { frames: includes.map((frame) => ({ kind: 'include', source: frame.source, label: frame.label, span: { start: frame.start, end: frame.end } })) } : {}) })) });
  }
  const bytes = new TextEncoder().encode(text);
  const sourceSignature = fileBacked ? createHash('sha256').update(sourceBytes ?? bytes).digest('hex') : null;
  const origin = { name, ...(fileBacked ? { sourceDirectory: dirname(identity) } : {}), ...(includes.length ? { includes } : {}) };
  const parts = [];
  const slice = (span) => new TextDecoder().decode(bytes.subarray(span.start, span.end));
  const appendPart = (start, end, partLang) => {
    parts.push({ ...origin, text: slice({ start, end }), lang: partLang, offset: start, ...(sourceSignature ? { sourceSignature } : {}) });
  };
  const append = (end) => {
    appendPart(start, end, lang);
    for (const item of document.ast.items) {
      if (item.span.start < start || item.span.end > end) continue;
      if (item.declaresRuleWork) selection.ruleWork = true;
      if (item.kind === 'definition') selection.parts.push({ ...origin, text: slice(item.span), lang, offset: item.span.start });
    }
  };
  const include = async (path, optional, span) => {
    const rejectInclude = (code, message, tips) => {
      if (!selection.context) primarySource = { name, text };
      const detail = { code, severity: 'error', message, source: name, span, tips };
      throw Object.assign(diagnosticError(`${detail.code}: ${detail.message}`, detail.code), { span, diagnostics: [detail] });
    };
    const homeRelative = path.startsWith('~/');
    const childIsKash = /\.(?:kash|ksh)$/.test(path);
    if (!fileBacked && !isAbsolute(path) && !homeRelative) {
      rejectInclude('RES_INVALID', `relative include requires a file-backed source; this fragment was supplied ${name === '<stdin>' ? 'on stdin' : 'inline'}`, ['save this fragment as a .km or .kash file and run that file']);
    }
    if (lang === 'kash' && !childIsKash) {
      rejectInclude('RES_INVALID', 'Kash includes require a .kash or .ksh source');
    }
    if (homeRelative) path = join(homedir(), path.slice(2));
    const included = normalize(isAbsolute(path) ? path : join(dirname(name), path));
    selection.watchedSources?.add(resolve(sourceDirectory, included));
    if ([...active, identity].includes(resolve(sourceDirectory, included))) {
      if (!selection.context) primarySource = { name, text };
      const detail = { code: 'DEP_CYCLE', severity: 'error', message: `include cycle: ${included}`, source: name, span };
      throw Object.assign(diagnosticError(`${detail.code}: ${detail.message}`, detail.code), { span, diagnostics: [detail] });
    }
    let child;
    const filename = resolve(sourceDirectory, included);
    const context = selection.context;
    if (context && (!context.grants.read || !pathGranted(filename, context.readRoots))) {
      rejectInclude('CAP_DENIED', 'read access denied for included source');
    }
    try { child = await readFile(filename, { signal: context?.signal }); }
    catch (error) {
      if (context?.signal.aborted) throw diagnosticError('invocation cancelled', 'EXEC_CANCELLED');
      if (optional && error.code === 'ENOENT') return;
      if (!selection.context) primarySource = { name, text };
      const detail = { code: 'FS_ERR', severity: 'error', message: `cannot read included source: ${included}`, source: name, span };
      throw Object.assign(diagnosticError(`${detail.code}: ${detail.message}`, detail.code), { span, diagnostics: [detail] });
    }
    const childLang = childIsKash ? 'kash' : lang;
    parts.push(...await expandSessionIncludes(module, sourceDirectory, included, child.toString('utf8'), childLang, [...active, identity], true, validate, selection, [...includes, { source: name, label: included, start: span.start, end: span.end }], child));
  };
  const includeItem = (item) => {
    if (item.batch) {
      const detail = { code: 'FEATURE_UNSUP', severity: 'error', message: 'batch includes require the native Kame CLI', source: name, span: item.span };
      throw Object.assign(diagnosticError(detail.message, detail.code), { span: item.span, diagnostics: [detail] });
    }
    return include(item.path, item.optional, item.span);
  };
  // The portable parser validates every branch before the host selects one.
  const compose = async (branches) => {
    for (const branch of branches) {
      const condition = branch.condition;
      if (condition) {
        let selected;
        try {
          selected = await module.compositionCondition({ sources: selection.parts, condition: { ...origin, text: slice(condition.span), offset: condition.span.start }, defines: selection.defines, environment: selection.environment, directory: selection.context?.cwd ?? process.cwd() }, selection.context ?? selection.hostContext, selection.discoveries && ((observed) => {
            selection.discoveries.push(...observed);
            selection.declarationState?.(observed);
          }));
        } catch (error) {
          if (!selection.context) primarySource = { name, text };
          error.span ??= condition.span;
          const details = error.diagnostics ?? [{ code: error.code ?? 'EXPR_INVALID', severity: 'error', message: error.message }];
          error.diagnostics = details.map((detail) => detail.source ? detail : { ...detail, source: name, span: condition.span });
          throw error;
        }
        if (!selected) continue;
      }
      for (const item of branch.items) {
        if (item.kind === 'include') await includeItem(item);
        else if (item.expandsSources) await compose(item.branches);
        else if (item.kind === 'rule' || item.kind === 'for' || item.kind === 'generate' || item.kind === 'composition') {
          if (item.declaresRuleWork) selection.ruleWork = true;
          appendPart(item.span.start, item.span.end, 'km');
        }
        else if (item.kind === 'let') {
          if (!selection.context) primarySource = { name, text };
          const detail = { code: 'FEATURE_UNSUP', severity: 'error', message: 'execution of declaration-time let is not available', source: name, span: item.span };
          if (includes.length) detail.frames = includes.map((frame) => ({ kind: 'include', source: frame.source, label: frame.label, span: { start: frame.start, end: frame.end } }));
          throw Object.assign(diagnosticError(detail.message, detail.code), { span: item.span, diagnostics: [detail] });
        }
      }
      break;
    }
  };
  let start = 0;
  for (const item of document.ast.items) {
    if (!item.expandsSources) continue;
    append(item.span.start);
    if (item.kind === 'include') await includeItem(item);
    else await compose(item.branches);
    start = item.span.end;
  }
  append(bytes.length);
  return parts;
}

async function runFmt(module, inv) {
  if (inv.files.length === 0) {
    const name = inv.inputs[0].kind === 'command' ? '<command:1>' : '<stdin>';
    const text = inv.inputs[0].kind === 'command' ? inv.inputs[0].value : await readStdin();
    const bytes = await module.format(inv.lang, name, text, inv.indent, inv.indentWidth, inv.comment);
    const changed = Buffer.from(bytes).toString('utf8') !== text;
    const action = inv.check ? 'check' : 'format';
    if (jsonMode) writeDataResult('format-result', { source: name, action, changed }, bytes, action === 'format');
    else if (inv.check) {
      if (changed) stdout.write(`${name}\n`);
      stderr.write(`${styled('status.success', 'done')} fmt ${name} · ${changed ? 'would change' : 'unchanged'}\n`);
    } else stdout.write(bytes);
    formatCounts.completed++;
    return inv.check && changed ? 1 : 0;
  }
  let different = false;
  for (const file of inv.files) {
    const name = isAbsolute(file) || inv.directory === '.' ? file : `${inv.directory}/${file}`;
    let text;
    try {
      text = await readFile(file, 'utf8');
    } catch (error) {
      return failure('FS_ERR', `cannot read source: ${file}`);
    }
    primarySource = { name, text };
    const bytes = await module.format(inv.lang === 'km' ? 'km-file' : inv.lang, name, text, inv.indent, inv.indentWidth, inv.comment);
    const changed = new TextDecoder().decode(bytes) !== text;
    if (inv.check && changed) different = true;
    if (inv.inPlace && changed) {
      try {
        await writeFileAtomic(file, bytes);
      } catch (error) {
        return failure('FS_ERR', `cannot replace source: ${file}`);
      }
    }
    const action = inv.check ? 'check' : inv.inPlace ? 'in-place' : 'format';
    if (jsonMode) writeDataResult('format-result', { source: name, action, changed }, bytes, action === 'format');
    else if (action === 'format') stdout.write(bytes);
    else {
      if (inv.check && changed) stdout.write(`${name}\n`);
      stderr.write(`${styled('status.success', 'done')} fmt ${name} · ${changed ? inv.check ? 'would change' : 'formatted' : 'unchanged'}\n`);
    }
    formatCounts.completed++;
  }
  return different ? 1 : 0;
}

async function runPlan(module, inv, sourceDirectory) {
  return runGraph(module, inv, sourceDirectory);
}

async function runList(module, inv, sourceDirectory) {
  const source = await discoverBuildSource(module, inv, sourceDirectory);
  if (source === null) return failure('BUILD_NO_SOURCE', BUILD_NO_SOURCE_MESSAGE);
  primarySource = source;
  const context = contextFor(inv);
  context.inspection = true;
  context.grants.write = false;
  context.grants.run = false;
  const bytes = await module.graphJSON(source.compiled, inv.targets[0] || '', 0, jsonMode ? graphKinds.list : graphKinds.listReport, false, source.name, context);
  writeReport('list', JSON.parse(Buffer.from(bytes).toString('utf8')));
  return 0;
}

async function runGraph(module, inv, sourceDirectory) {
  const source = await discoverBuildSource(module, inv, sourceDirectory);
  if (source === null) return failure('BUILD_NO_SOURCE', BUILD_NO_SOURCE_MESSAGE);
  primarySource = source;
  const targets = source.targets;
  if (inv.name !== 'plan' && targets.length !== 1) return usageError('OPT_VALUE_INVALID', `${inv.name} requires exactly one target`);
  const kind = inv.name === 'plan' ? graphKinds.planRoots : graphKinds[inv.name];
  const context = contextFor(inv);
  context.inspection = true;
  context.grants.write = false;
  context.grants.run = false;
  const queryTarget = inv.name === 'plan' ? JSON.stringify(targets) : targets[0];
  const bytes = await module.graphJSON(source.compiled, queryTarget, inv.depth, kind, inv.name === 'plan' ? inv.affected : inv.expand, source.name, context);
  const result = JSON.parse(Buffer.from(bytes).toString('utf8'));
  if (result.type === 'diagnostic') {
    if (jsonMode) stdout.write(`${JSON.stringify(result)}\n`);
    else stderr.write(renderDiagnostic(result.diagnostic, source, 80));
    return 1;
  }
  writeReport(`${inv.name} ${targets.join(' ')} · depth ${inv.depth}`, result, inv.verbose);
  return 0;
}

function shortReportField(text) {
  return /[\x00-\x1f\x7f]/u.test(text) ? JSON.stringify(text).replaceAll('\x7f', '\\u007f') : text;
}

async function runTools(module, inv, sourceDirectory) {
  const check = inv.args[0] === 'check';
  let targets = inv.targets;
  if (!check && targets.length !== 0) return usageError('OPT_VALUE_INVALID', 'tools does not accept targets');
  if (check && targets.length === 0) return usageError('OPT_VALUE_INVALID', 'tools check requires at least one target');
  const source = await discoverBuildSource(module, inv, sourceDirectory);
  if (source === null) return failure('BUILD_NO_SOURCE', BUILD_NO_SOURCE_MESSAGE);
  primarySource = source;
  if (check) {
    targets = await module.targetOperands(source.compiled, targets, source.name, contextFor(inv));
    if (targets.length === 0) return usageError('OPT_VALUE_INVALID', 'tools check requires at least one target');
    let failed = false;
    for (const target of targets) {
      const context = contextFor(inv);
      context.cliReport = true;
      context.inspection = true;
      context.grants.write = false;
      context.grants.run = false;
      const text = module.decode0(await module.toolsCheck(source.compiled, target, source.name, context));
      let targetFailed = false;
      for (const line of text.split('\n').filter(Boolean)) {
        const event = JSON.parse(line);
        if (event.type === 'tools-check-result') { if (inv.json) stdout.write(`${line}\n`); continue; }
        if (inv.json) stdout.write(`${line}\n`);
        else { clearDashboard(); stderr.write(renderDiagnostic(event.diagnostic, source, 80)); }
        failed = true;
        targetFailed = true;
        invocationHadDiagnostic = true;
      }
      if (!jsonMode && !targetFailed) stderr.write(`${styled('status.success', 'done')} tools check ${target}\n`);
    }
    return failed ? 1 : 0;
  }
  const names = await module.toolNames(source.compiled, source.name, contextFor(inv));
  writeReport('tools', names.map((name) => ({ name, path: resolveTool(name, inv.toolOverrides) })));
  return 0;
}

async function runCat(module, inv, sourceDirectory) {
  const source = await discoverBuildSource(module, inv, sourceDirectory);
  if (source === null) return failure('BUILD_NO_SOURCE', BUILD_NO_SOURCE_MESSAGE);
  primarySource = source;
  const targets = source.targets;
  if (targets.length !== 1) return usageError('OPT_VALUE_INVALID', 'cat requires exactly one target');
  const target = targets[0];
  try {
    const context = { ...contextFor(inv), api: true, events: [] };
    const { kind, bytes, events } = await module.materialize(source.compiled, target, context, source.name);
    if (kind === 1) {
      if (jsonMode) {
        const value = events.findLast((event) => event.type === 'target-value' && event.target === target);
        if (!value) throw Object.assign(new Error('typed artifact value unavailable'), { code: 'HOST_FAIL' });
        stdout.write(`${JSON.stringify(value)}\n`);
      } else {
        const value = events.findLast((event) => event.type === 'target-value' && event.target === target);
        if (!value) throw Object.assign(new Error('typed artifact value unavailable'), { code: 'HOST_FAIL' });
        const output = catHumanOutput(value.value);
        if (output === undefined) return failure('VAL_NOT_JSON', 'definition value has no JSON representation');
        stdout.write(output);
      }
      return 0;
    }
    if (kind === 2) {
      const name = new TextDecoder().decode(bytes);
      try {
        writeArtifact(target, await readFile(name));
        return 0;
      } catch (error) {
        return failure('FS_ERR', `cannot read artifact: ${error.message}`);
      }
    }
    return failure('NO_ARTIFACT', 'target has no readable artifact');
  } catch (error) {
    if (error.code === 'TGT_NO_RULE' && isPathTarget(target) && existsSync(target)) {
      writeArtifact(target, await readFile(target));
      return 0;
    }
    throw error;
  }
}

function writeArtifact(target, bytes) {
  if (!jsonMode) { stdout.write(bytes); return; }
  if (!bytes.length) writeDataResult('artifact', { target }, bytes);
  for (let start = 0; start < bytes.length; start += 32768) writeDataResult('artifact', { target }, bytes.subarray(start, start + 32768));
}

// catHumanOutput renders a typed target-value for human `do cat`: text and
// bytes stay raw so pipelines receive exact content, while every other
// JSON-native value prints as plain JSON. Values without a JSON
// representation yield undefined so the caller fails with VAL_NOT_JSON.
function catHumanOutput(typed) {
  if (!typed || typeof typed.kind !== 'string') return undefined;
  if (typed.kind === 'string') return typed.data ?? '';
  if (typed.kind === 'bytes') {
    if (typed.encoding === 'base64') return Buffer.from(typed.data ?? '', 'base64');
    return typed.data ?? '';
  }
  const plain = catPlainJSON(typed);
  if (plain === undefined) return undefined;
  return JSON.stringify(plain);
}

function catPlainJSON(typed, depth = 0) {
  if (!typed || depth >= 256) return undefined;
  switch (typed.kind) {
    case 'nil': return null;
    case 'bool': return !!typed.data;
    case 'int': return typed.data;
    case 'float': {
      const n = typed.data;
      if (typeof n !== 'number' || !Number.isFinite(n)) return undefined;
      return Object.is(n, -0) ? 0 : n;
    }
    case 'string': return typed.data ?? '';
    case 'bytes': {
      // Nested bytes only survive as UTF-8 text; binary has no plain JSON form.
      if (typed.encoding === 'base64') return undefined;
      return typed.data ?? '';
    }
    case 'list': {
      if (!Array.isArray(typed.items)) return undefined;
      const out = [];
      for (const item of typed.items) {
        const v = catPlainJSON(item, depth + 1);
        if (v === undefined) return undefined;
        out.push(v);
      }
      return out;
    }
    case 'record': {
      if (!Array.isArray(typed.fields)) return undefined;
      const out = {};
      for (const field of typed.fields) {
        const v = catPlainJSON(field.value, depth + 1);
        if (v === undefined) return undefined;
        out[field.name] = v;
      }
      return out;
    }
    default: return undefined;
  }
}

async function watchFingerprint(memory, kind, name, metadata = false) {
  if (kind === 'glob') {
    try {
      const digest = createHash('sha256');
      for (const path of resourceWildcard(memory, name)) digest.update(path).update('\0');
      return digest.digest('hex');
    } catch { return 'unavailable'; }
  }
  let content = 'not-file';
  try {
    if ((await statResource(memory, name)).isFile()) {
      const digest = await resourceDigest(memory, name);
      if (digest) content = digest.sha256;
    }
  } catch (error) {
    content = error.code === 'ENOENT' || error.code === 'ENOTDIR' ? 'missing' : `error:${error.code ?? error.message}`;
  }
  if (!metadata) return content;
  const views = [content];
  for (const noFollow of [false, true]) {
    try {
      const info = await statResource(memory, name, undefined, noFollow);
      views.push({ size: info.size, mode: info.mode, dir: info.isDirectory(), link: noFollow && info.isSymbolicLink() });
    } catch (error) { views.push(`error:${error.code ?? error.message}`); }
  }
  try { views.push(isMemoryResource(name) ? null : (await readlink(filesystemPath(name), { encoding: 'buffer' })).toString('hex')); }
  catch (error) { views.push(`error:${error.code ?? error.message}`); }
  return JSON.stringify(views);
}

function watchKey(kind, name) { return `${kind}\0${name}`; }

function isDeclarationWatchResource(kind) { return kind === 'discovery' || kind === 'declaration-source'; }

async function watchProbe(name) {
  // Windows ctime is creation time, not a reliable change timestamp.
  if (process.platform === 'win32' || isMemoryResource(name)) return null;
  const views = [];
  for (const noFollow of [false, true]) {
    try {
      const info = await (noFollow ? lstat : stat)(filesystemPath(name), { bigint: true });
      views.push([info.dev, info.ino, info.mode, info.size, info.mtimeNs, info.ctimeNs].map(String));
    } catch (error) {
      if (error.code !== 'ENOENT' && error.code !== 'ENOTDIR') return null;
      views.push('missing');
    }
  }
  return JSON.stringify(views);
}

async function scanWatchFingerprint(record, module, watch, notifications) {
  if (record.kind === 'declaration-source') {
    const stamp = await watchFingerprint(module.resources, 'file', record.name);
    return stamp === 'not-file' || stamp.startsWith('error:') ? 'unavailable' : stamp;
  }
  if (record.kind === 'discovery') {
    try { return await module.declarationFingerprint(watch, record); }
    catch { return 'unavailable'; }
  }
  if (record.scan !== undefined) {
    try { return module.watchGlobFingerprint(watch, record.name, resourceWildcard(module.resources, record.scan, record.commandGlob)); }
    catch { return 'unavailable'; }
  }
  if (record.sourceFile || record.kind !== 'file') return watchFingerprint(module.resources, record.kind, record.name, record.metadata);
  const probe = await watchProbe(record.name);
  if (probe !== null && probe === record.probe && record.probeMetadata === !!record.metadata) return record.stamp;
  const stamp = await watchFingerprint(module.resources, record.kind, record.name, record.metadata);
  const after = await watchProbe(record.name);
  // A coalesced notification may be the only hint for both edits.
  if (probe !== after) notifications.changed();
  record.probe = probe === after ? probe : null;
  record.probeMetadata = !!record.metadata;
  return stamp;
}

function reportWatchError(error, source) {
  if (error.diagnostics?.length) {
    for (const detail of error.diagnostics) {
      if (jsonMode) stdout.write(`${JSON.stringify({ schema: 1, type: 'diagnostic', diagnostic: detail })}\n`);
      else stderr.write(renderDiagnostic(detail, source, 80));
    }
    return;
  }
  const detail = lastDiagnostic ?? { code: error.code ?? 'HOST_FAIL', severity: 'error', message: error.message };
  if (jsonMode) stdout.write(`${JSON.stringify({ schema: 1, type: 'diagnostic', diagnostic: detail })}\n`);
  else stderr.write(renderDiagnostic(detail, source, 80));
}

// CLI-only subscriptions. The embedded API retains explicit invalidation for
// custom hosts. Directory events are hints; existing fingerprints decide changes.
class WatchNotifications {
  constructor(signal) {
    this.signal = signal;
    this.watchers = [];
    this.dirty = true;
    this.complete = false;
    this.wake = null;
    this.abort = () => this.wake?.();
    signal.addEventListener('abort', this.abort);
  }

  changed() { this.dirty = true; this.wake?.(); }

  sync(records) {
    const directories = new Set();
    const traversed = new Set();
    let complete = true;
    const add = (directory, recursive = false, depth = 0) => {
      if (depth > 128) { complete = false; return; }
      directory = resolve(directory);
      while (true) {
        try { if (statSync(directory).isDirectory()) break; }
        catch (error) { if (error.code !== 'ENOENT' && error.code !== 'ENOTDIR') complete = false; }
        const parent = dirname(directory);
        if (parent === directory) { complete = false; return; }
        directory = parent;
        recursive = false;
      }
      directories.add(directory);
      if (!recursive || traversed.has(directory)) return;
      // ponytail: cover the whole glob-root subtree; prune by pattern if watch
      // limits or traversal cost become material. Failed coverage enables polling.
      traversed.add(directory);
      try {
        for (const entry of readdirSync(directory, { withFileTypes: true })) {
          if (entry.isDirectory()) add(join(directory, entry.name), true, depth + 1);
        }
      } catch { complete = false; }
    };
    for (const record of records) {
      let subject = record.scan ?? record.name;
      if (isMemoryResource(subject)) { complete = false; continue; }
      if (record.kind === 'discovery' && !isFileResource(subject)) subject = resolve(record.directory, subject);
      const rawName = filesystemPath(subject);
      const name = process.platform === 'win32' ? rawName.replaceAll('\\', '/') : rawName;
      if (record.kind === 'glob' || record.kind === 'discovery') {
        const root = globRoot(name);
        add(root === name ? dirname(name) : root, true);
      } else {
        add(dirname(name));
        try { add(dirname(realpathSync(name))); } catch {}
        // Also observe creation of a dangling symlink's target.
        try { add(dirname(resolve(dirname(name), readlinkSync(name)))); } catch {}
      }
    }
    const next = [];
    for (const directory of directories) {
      try {
        const watcher = fsWatch(directory, () => this.changed());
        watcher.on('error', () => { this.complete = false; this.changed(); watcher.close(); });
        next.push(watcher);
      } catch { complete = false; }
    }
    for (const watcher of this.watchers) watcher.close();
    this.watchers = next;
    this.complete = complete;
  }

  async wait(milliseconds) {
    if (this.signal.aborted) return;
    // Yield to I/O even when another scan is already queued (host requests and
    // signal callbacks must not be starved by a chain of resolved promises).
    if (this.dirty) milliseconds = 0;
    await new Promise((done) => {
      const timer = setTimeout(finish, milliseconds);
      const self = this;
      function finish() { clearTimeout(timer); self.wake = null; done(); }
      this.wake = finish;
    });
  }

  close() {
    for (const watcher of this.watchers) watcher.close();
    this.watchers = [];
    this.signal.removeEventListener('abort', this.abort);
    this.wake?.();
  }
}

async function runPrimaryWatch(module, inv, noArguments, sourceDirectory) {
  const cancellation = new AbortController();
  invocationCancellations.add(cancellation);
  let finishDisposal;
  const disposal = new Promise((resolveDisposal) => { finishDisposal = resolveDisposal; });
  invocationDisposals.add(disposal);
  watchDisposalActive = true;
  const context = contextFor(inv);
  const notifications = new WatchNotifications(cancellation.signal);
  context.human = inv.json !== true;
  const watchedSources = new Set();
  let source = null;
  let watch = null;
  let fingerprints = new Map();
  let pending = new Map();
  let lastScan = 0;
  let lastChange = 0;
  let reported = new Set();
  let status = 0;
  let cycle = 0, cycleFinished = false, cycleFailed = false, cycleStarted = performance.now();
  const debounceMS = Number.isInteger(inv.watchDebounceMS) ? inv.watchDebounceMS : 100;
  let cancelledForChange = false, cycleCancelled = false;
  const startCycle = () => {
    clearDashboard(); cycle++; cycleStarted = performance.now(); cycleFinished = false; cycleFailed = false; watchIdle = false;
    cycleCancelled = false;
    watchCycle = cycle;
    resetProgress();
    buildStartedAt = cycleStarted;
    if (jsonMode) stdout.write(`${JSON.stringify({ schema: 1, type: 'watch-cycle-started', cycle })}\n`);
  };
  const finishCycle = () => {
    if (cycleFinished) return;
    clearDashboard();
    const outcome = cycleFailed || buildProgress.failed ? 'failure' : cycleCancelled ? 'cancelled' : 'success';
    watchCycleElapsed = Math.max(0, Math.floor(performance.now() - cycleStarted));
    if (jsonMode) {
      stdout.write(`${JSON.stringify({ schema: 1, type: 'watch-cycle-finished', cycle, status: outcome, elapsedMS: Math.max(0, Math.floor(performance.now() - cycleStarted)), completed: buildProgress.completed, failed: buildProgress.failed, cancelled: buildProgress.cancelled })}\n`);
      stdout.write(`${JSON.stringify({ schema: 1, type: 'watch-idle', cycle, status: outcome })}\n`);
    } else {
      printSummary(buildProgress, outcome === 'failure' ? 1 : outcome === 'cancelled' ? 130 : 0, watchCycleElapsed, `watch cycle ${cycle}`);
      stderr.write(`watch · waiting for changes · last cycle ${outcome} · Ctrl+C to stop\n`);
    }
    cycleFinished = true; watchIdle = true;
    finishTaskbar(outcome === 'success' ? 0 : 1);
  };
  if (!inv.json) stderr.write(`Watching filesystem resources (OS notifications; 10s reconciliation; 200ms polling fallback; ${debounceMS}ms debounce${inv.cancelOnChange ? '; cancel on change' : ''})\n`);

  const seedSources = async () => {
    for (const name of watchedSources) {
      const key = watchKey('file', name);
      if (!fingerprints.get(key)?.sourceFile) {
        notifications.changed();
        fingerprints.set(key, { kind: 'file', name, stamp: await watchFingerprint(module.resources, 'file', name), sourceFile: true });
      }
    }
  };
  const seedDiscoveries = (resources, replace = false) => {
    const retained = new Set();
    for (const resource of resources) {
      const key = watchKey(resource.kind, resource.name);
      retained.add(key);
      if (!fingerprints.has(key)) notifications.changed();
      fingerprints.set(key, { ...resource, stamp: resource.signature });
    }
    if (replace) for (const [key, record] of fingerprints) {
      if (isDeclarationWatchResource(record.kind) && !retained.has(key)) { fingerprints.delete(key); notifications.changed(); }
    }
  };
  const compile = async () => {
    const reloading = watch !== null;
    watchedSources.clear();
    sourceTexts.clear();
    source = null;
    primarySource = null;
    startCycle();
    try {
      source = await discoverBuildSource(module, inv, sourceDirectory, watchedSources, (resources) => seedDiscoveries(resources));
      if (source === null) {
        cycleFailed = true;
        if (!noArguments) reportWatchError(Object.assign(new Error(BUILD_NO_SOURCE_MESSAGE), { code: 'BUILD_NO_SOURCE' }), null);
        await seedSources();
        return reloading;
      }
      primarySource = source;
      lastDiagnostic = null;
      const targets = source.targets;
      const compileContext = { ...context, signal: cancellation.signal, declarationState: seedDiscoveries };
      if (reloading) await module.reloadWatch(watch, source.compiled, targets, source.name, compileContext);
      else {
        watch = await module.beginWatch(source.compiled, targets, source.name, { ...compileContext, signal: undefined });
      }
      const snapshot = module.watchSnapshot(watch);
      await seedSources();
      // Failed loads retain attempted paths for repair. A successful load
      // replaces them before runtime inputs claim any formerly included file.
      for (const [key, record] of fingerprints) {
        if (record.sourceFile && !watchedSources.has(record.name)) { fingerprints.delete(key); notifications.changed(); }
      }
      await syncWatchResources(snapshot);
      return true;
    } catch (error) {
      cycleFailed = true;
      reportWatchError(error, source);
      await seedSources();
      return reloading;
    }
  };
  const syncWatchResources = async (snapshot) => {
    const active = new Set();
    for (const resource of snapshot.resources ?? []) {
      const key = watchKey(resource.kind, resource.name);
      active.add(key);
      const tracked = fingerprints.get(key);
      // The resource node can appear before the suspended operation accepts its
      // metadata/link observation. Promote the live watch when that view arrives.
      if (tracked && resource.metadata && !tracked.metadata) {
        notifications.changed();
        tracked.metadata = true;
        tracked.stamp = 'unobserved';
      }
      if (!tracked || tracked.stamp === null) {
        notifications.changed();
        const stamp = resource.metadata ? 'unobserved' : resource.missing === true ? 'missing' : resource.signature ?? await scanWatchFingerprint(resource, module, watch, notifications);
        if (!tracked) fingerprints.set(key, { ...resource, stamp });
        else tracked.stamp = stamp;
      }
    }
    for (const [key, record] of fingerprints) {
      if (!record.sourceFile && !isDeclarationWatchResource(record.kind) && !active.has(key)) { fingerprints.delete(key); notifications.changed(); }
    }
  };
  const shouldScan = (now) => notifications.dirty || now - lastScan >= (notifications.complete ? 10000 : 200);

  try {
    let active = await compile();
    while (!cancellation.signal.aborted) {
      let busy = false;
      if (active) {
        await module.waitReady(watch.instance, watch.context);
        const step = module.drainWatch(watch);
        if (step === 1) module.serviceWatchRequest(watch);
        if (watch.hostError) throw watch.hostError;
        // Check each active tick for newly observed inputs; idle ticks only
        // need the graph when reconciling notifications or servicing host work.
        if (!cycleFinished || step === 1 || shouldScan(Date.now())) {
          const snapshot = module.watchSnapshot(watch);
          busy = snapshot.busy;
          if (!busy && !cycleFinished) {
            for (const resource of snapshot.changedInputs ?? []) {
              const key = watchKey(resource.kind, resource.name);
              if (!pending.has(key)) { pending.set(key, resource); lastChange = Date.now(); }
            }
          }
          await syncWatchResources(snapshot);
          for (const root of snapshot.roots ?? []) {
            if (!root.done || !root.diagnosticJSON) continue;
            const key = `${root.index}:${root.revision}:${root.generation}`;
            if (reported.has(key)) continue;
            reported.add(key);
            cycleFailed = true;
            const encoded = JSON.parse(root.diagnosticJSON);
            const detail = encoded.diagnostic ?? encoded;
            if (jsonMode) stdout.write(`${JSON.stringify({ schema: 1, type: 'diagnostic', diagnostic: detail })}\n`);
            else stderr.write(renderDiagnostic(detail, source, 80));
          }
          if (!busy) finishCycle();
        }
      }
      if (!active) finishCycle();

      const now = Date.now();
      if (shouldScan(now)) {
        await seedSources();
        notifications.dirty = false;
        notifications.sync(fingerprints.values());
        for (const [key, record] of fingerprints) {
          const stamp = await scanWatchFingerprint(record, module, watch, notifications);
          if (record.stamp === null) { record.stamp = stamp; continue; }
          if (stamp !== record.stamp) {
            if (active && busy && !record.sourceFile && record.kind === 'file') {
              module.invalidateWatch(watch, [{ kind: record.kind, name: record.name, observedOnly: true }]);
            }
            clearDashboard();
            if (!jsonMode) stderr.write(`info watch: change queued: ${record.pattern ?? record.name}\n`);
            record.stamp = stamp;
            pending.set(key, { kind: record.kind, name: record.name, pattern: record.pattern });
            if (record.sourceFile) pending.set(`source\0${record.name}`, { kind: 'source', name: record.name });
            lastChange = now;
          }
        }
        lastScan = now;
      }

      if (inv.cancelOnChange && active && busy && pending.size && !cancelledForChange) {
        const changed = [...pending.values()].filter((item) => item.kind === 'file' || item.kind === 'glob');
        const declarations = [...pending.values()].filter((item) => isDeclarationWatchResource(item.kind));
        const message = module.watchCancellationMessage(watch, changed) + declarations.map((item) => `\n  ${item.pattern}`).join('');
        const diagnostic = { code: 'INPUT_CHANGE_CANCELLED', severity: 'warning', message };
        clearDashboard();
        if (jsonMode) stdout.write(`${JSON.stringify({ schema: 1, type: 'input-warning', target: '', node: 0, generation: 0, attempt: 0, diagnostic })}\n`);
        else stderr.write(renderDiagnostic(diagnostic, source, 80));
        module.cancelWatchActive(watch);
        cancelledForChange = true;
        cycleCancelled = true;
        finishCycle();
      }

      if (pending.size && now - lastChange >= debounceMS && (!active || !busy)) {
        const sourceChanged = [...pending.values()].some((item) => item.kind === 'source' || isDeclarationWatchResource(item.kind));
        if (sourceChanged || !active) {
          if (sourceChanged) fingerprints = new Map([...fingerprints].filter(([, record]) => record.sourceFile || isDeclarationWatchResource(record.kind)));
          reported = new Set();
          pending.clear();
          active = await compile();
          lastScan = Date.now();
        } else {
          startCycle();
          const resources = [...pending.values()].filter((item) => item.kind === 'file' || item.kind === 'glob');
          if (resources.length) module.invalidateWatch(watch, resources);
          if (cancelledForChange) await module.restartWatch(watch, watch.targets);
          pending.clear();
          reported = new Set();
        }
        cancelledForChange = false;
        notifications.changed();
      }
      const interval = notifications.complete ? 10000 : 200;
      const scanDue = Math.max(1, interval - (Date.now() - lastScan));
      const debounceWait = pending.size && now - lastChange < debounceMS ? debounceMS - (now - lastChange) : scanDue;
      await notifications.wait(Math.min(busy ? 10 : 1000, debounceWait, scanDue));
    }
  } catch (error) {
    if (!cancellation.signal.aborted) {
      reportWatchError(error, source);
      status = 1;
    } else if (interruptedStatus) status = interruptedStatus;
  } finally {
    notifications.close();
    if (watch) {
      try { await module.disposeWatch(watch); } catch { status = status || 1; }
    }
    invocationCancellations.delete(cancellation);
    invocationDisposals.delete(disposal);
    watchDisposalActive = false;
    finishDisposal();
  }
  return interruptedStatus || status;
}

async function runPrimary(module, inv, noArguments, sourceDirectory) {
  if (inv.watch) return runPrimaryWatch(module, inv, noArguments, sourceDirectory);
  const source = await discoverBuildSource(module, inv, sourceDirectory);
  if (source === null) {
    if (noArguments) {
      const help = await module.parseCLI('@help', ['--output', outputMode]);
      stdout.write(help.help);
      return 0;
    }
    return failure('BUILD_NO_SOURCE', BUILD_NO_SOURCE_MESSAGE);
  }
  primarySource = source;
  resetProgress();
  buildStartedAt = performance.now();
  const context = contextFor(inv);
  context.human = inv.json !== true;
  const targets = source.targets;
  if (inv.dryRun) {
    const sourceParts = source.compiled;
    context.compositionDiscoveries = sourceParts.compositionDiscoveries;
    context.declarationScans = sourceParts.declarationScans;
    context.declarationSources = sourceParts.declarationSources;
    const fragments = sourceParts.map((part, index) => ({
      ...part,
      name: part.name ?? source.name,
      entries: index + 1 === sourceParts.length ? targets : [],
      inline: index + 1 === sourceParts.length ? 0 : 1,
    }));
    return module.runSession(fragments, inv, context);
  }
  if (context.grants.write) context.digestDirectory = digestCacheDirectory();
  let failed = false;
  try {
    lastDiagnostic = null;
    const results = await module.materializeMany(source.compiled, targets, context, source.name);
    for (const { kind, bytes } of results) if (kind === 1 && !inv.json) stdout.write(bytes);
  } catch (error) {
    if (inv.json === true) throw error;
    if (error.diagnostics) {
      for (const detail of error.diagnostics) stderr.write(renderDiagnostic(detail, primarySource, 80));
      return 1;
    }
    failed = true;
    const detail = error.diagnostics?.[0] ?? lastDiagnostic ?? { code: error.code ?? 'HOST_FAIL', severity: 'error', message: error.message };
    if (!error.diagnostics && !lastDiagnostic && error.span !== undefined) { detail.source = source.name; detail.span = error.span; }
    if (!detail.target && detail.code !== 'PARSE_ERR') detail.target = targets[0];
    stderr.write(renderDiagnostic(detail, primarySource, 80));
  }
  return failed ? 1 : 0;
}

async function dispatch(module, inv, noArguments) {
  module.beginPresentation();
  try { return await dispatchInvocation(module, inv, noArguments); }
  finally { emitTaskbar(0, 0); taskbarEnabled = false; clearDashboard(); module.endPresentation(); }
}

async function dispatchInvocation(module, inv, noArguments) {
  presentationModule = module;
  presentationDryRun = inv.dryRun;
  configurePresentation(inv);
  if (noArguments && !BUILD_SOURCE_CANDIDATES.some((name) => existsSync(name))) {
    const help = await module.parseCLI('@help', ['--output', outputMode]);
    stdout.write(help.help); return 0;
  }
  presentationCommand = inv.name || 'build';
  taskbarEnabled = !jsonMode && outputMode === 'ansi' && !inv.dryRun && ['', 'run'].includes(inv.name) && stderr.isTTY === true && env.TERM !== 'dumb';
  taskbarState = -1; taskbarPercent = 0;
  emitTaskbar(3, 0);
  presentationSubject = inv.targets[0] || (inv.inputs?.[0]?.kind === 'file' ? inv.inputs[0].value : inv.inputs?.length ? '<command:1>' : 'default');
  invocationHadDiagnostic = false;
  dashboardRows = 0; dashboardFrame = ''; dashboardUnsafe = false; dashboardPending = false; dashboardLast = 0;
  watchIdle = false;
  watchCycle = 0; watchCycleElapsed = 0;
  formatCounts = { completed: 0, failed: 0, cancelled: 0 };
  const started = performance.now();
  if (inv.dryRun && !jsonMode) stderr.write(`info ${presentationCommand}: dry-run · no effects or processes\n`);
  const streaming = ['', 'run', 'render', 'cat', 'fmt'].includes(inv.name) || (inv.name === 'cache' && inv.args[0] === 'clean') || (inv.name === 'tools' && inv.args[0] === 'check');
  if (streaming && jsonMode) stdout.write(`${JSON.stringify({ schema: 1, type: 'invocation-started', command: presentationCommand, ...(inv.dryRun ? { dryRun: true } : {}) })}\n`);
  let status;
  try { status = await dispatchCommand(module, inv, noArguments); }
  catch (error) {
    invocationHadDiagnostic = true; clearDashboard();
    const details = error.diagnostics ?? [lastDiagnostic ?? { code: error.code ?? 'HOST_FAIL', severity: 'error', message: error.message, ...(error.span !== undefined && primarySource ? { source: primarySource.name, span: error.span } : {}) }];
    if (jsonMode) {
      const records = details.map((detail) => ({ schema: 1, type: 'diagnostic', diagnostic: detail }));
      if (streaming || inv.name === 'plan') for (const record of records) stdout.write(`${JSON.stringify(record)}\n`);
      else stdout.write(`${JSON.stringify(records.length === 1 ? records[0] : records)}\n`);
    } else for (const detail of details) stderr.write(renderDiagnostic(detail, primarySource, diagnosticFormat === 'human' ? stderr.columns || 80 : 80));
    status = interruptedStatus || processExitStatus(details[0], inv.name === 'run');
  }
  clearDashboard();
  if (inv.name === 'fmt' && status && invocationHadDiagnostic) formatCounts.failed++;
  if (streaming && jsonMode) {
    const outcome = interruptedStatus || (buildProgress?.cancelled && !buildProgress.failed && status) ? 'cancelled' : status === 0 ? 'success' : inv.name === 'fmt' && !invocationHadDiagnostic ? 'different' : 'failure';
    const counts = inv.name === 'fmt' ? formatCounts : ['', 'run'].includes(inv.name) ? { completed: buildProgress?.completed ?? 0, failed: buildProgress?.failed ?? 0, cancelled: buildProgress?.cancelled ?? 0 } : {};
    stdout.write(`${JSON.stringify({ schema: 1, type: 'summary', command: presentationCommand, status: outcome, exitStatus: status, elapsedMS: Math.max(0, Math.floor(performance.now() - started)), ...counts })}\n`);
  }
  const humanCounts = inv.name === 'fmt' ? formatCounts : buildProgress;
  if (!jsonMode && (inv.name !== 'fmt' || inv.check || (inv.inPlace && inv.files.length)) && humanCounts && humanCounts.completed + humanCounts.failed + humanCounts.cancelled !== 0) printSummary(humanCounts, status, performance.now() - started);
  finishTaskbar(status);
  return status;
}

async function dispatchCommand(module, inv, noArguments) {
  lastDiagnostic = null;
  buildProgress = null;
  primarySource = null;
  sourceTexts.clear();
  const sourceDirectory = process.cwd();
  applyDirectory(inv);
  if (inv.name === 'pick') {
    diagnostic('FEATURE_UNSUP', 'interactive pick requires the native POSIX CLI');
    return 1;
  }
  if (inv.name === 'help') {
    const topic = inv.args[0] || 'do';
    const help = await module.parseCLI('@help', [topic, '--output', outputMode]);
    stdout.write(help.help);
    return 0;
  }
  if (inv.name === 'cache') return runCache(inv);
  if (inv.name === 'clean') {
    // Node's path-based fs APIs cannot bind ownership validation and removal
    // to a captured object or participate in the native descriptor project lock.
    // Never substitute lstat/hash/unlink, even when the ledger appears empty.
    const result = { schema: 1, type: 'clean-result', entries: [{ path: '', producer: '', state: 'error', reason: 'unsafe-or-unsupported-host-operation' }], removed: 0, preserved: 0, missing: 0, wouldRemove: 0, status: 1 };
    if (jsonMode) stdout.write(`${JSON.stringify(result)}\n`);
    else stderr.write('error clean: descriptor-relative output ownership is unavailable on this host\n');
    return 1;
  }
  if (inv.name === 'run' || inv.name === 'render') return runSession(module, inv, sourceDirectory);
  if (inv.name === 'parse') return runParse(module, inv);
  if (inv.name === 'fmt') return runFmt(module, inv);
  if (inv.name === 'plan') return runPlan(module, inv, sourceDirectory);
  if (inv.name === 'list') return runList(module, inv, sourceDirectory);
  if (inv.name === 'inputs' || inv.name === 'outputs' || inv.name === 'span') return runGraph(module, inv, sourceDirectory);
  if (inv.name === 'tools') return runTools(module, inv, sourceDirectory);
  if (inv.name === 'cat') {
    if (inv.dryRun) return featureUnsupported('--dry-run');
    return runCat(module, inv, sourceDirectory);
  }
  if (inv.dryRun) {
    const input = { kind: inv.command ? 'command' : inv.file === '-' ? 'stdin' : inv.file ? 'file' : 'discover', value: inv.command || inv.file || '', lang: 'km', entries: inv.targets };
    return runSession(module, { ...inv, name: 'run', inputs: [input] }, sourceDirectory);
  }
  return runPrimary(module, inv, noArguments === true, sourceDirectory);
}

function runCache(inv) {
  const action = inv.args?.[0];
  if (action !== 'list' && action !== 'clean') throw Object.assign(new Error('cache requires the list or clean action'), { code: 'OPT_VALUE_INVALID' });
  const buckets = [['tasks', '.kame/cache/tasks'], ['host', '.kame/cache/host'], ['file-context', '.kame/cache/file-context'], ['timing', '.kame/cache/timing']];
  if (action === 'list') {
    const records = [];
    for (const [backend, relative] of buckets) {
      const directory = join(process.cwd(), relative);
      let names;
      try { names = readdirSync(directory).sort(); }
      catch (error) { if (error.code === 'ENOENT') continue; throw Object.assign(new Error(`cannot inspect cache directory: ${error.message}`), { code: 'FS_ERR' }); }
      for (const key of names) {
        try {
          const info = lstatSync(join(directory, key));
          if (info.isFile()) records.push({ backend, key, bytes: info.size });
        } catch (error) {
          if (error.code !== 'ENOENT') throw Object.assign(new Error(`cannot inspect cache record: ${error.message}`), { code: 'FS_ERR' });
        }
      }
    }
  writeReport('cache list', records);
    return 0;
  }
  let removed = 0;
  let wouldRemove = 0;
  for (const [, relative] of buckets) {
    const directory = join(process.cwd(), relative);
    let names;
    try { names = readdirSync(directory).sort(); }
    catch (error) { if (error.code === 'ENOENT') continue; throw Object.assign(new Error(`cannot inspect cache directory: ${error.message}`), { code: 'FS_ERR' }); }
    for (const key of names) {
      try {
        if (lstatSync(join(directory, key)).isFile()) { if (inv.dryRun) wouldRemove++; else { unlinkSync(join(directory, key)); removed++; } }
      } catch (error) {
        if (error.code !== 'ENOENT') throw Object.assign(new Error(`cannot remove cache record: ${error.message}`), { code: 'FS_ERR' });
      }
    }
  }
  if (jsonMode) stdout.write(`${JSON.stringify({ schema: 1, type: 'cache-clean-result', removed, ...(inv.dryRun ? { dryRun: true, wouldRemove } : {}) })}\n`);
  else stderr.write(`${styled('status.success', 'done')} cache clean · ${inv.dryRun ? `would remove ${wouldRemove}` : `removed ${removed}`} cache records\n`);
  return 0;
}

function writeVersion(asJSON) {
  if (asJSON) stdout.write(`${JSON.stringify({ schema: 1, type: 'version', version: version(), buildID: 'unknown', buildTime: 'unknown', buildMode: 'wasm', runtime: 'WASM', ...versionIdentity() })}\n`);
  else stdout.write(`kame ${version()} (runtime=WASM)\n`);
}

async function main() {
  let args = argv.slice(2);
  const first = args[0];

  // Keep simple version requests usable before the WASM module is provisioned.
  if ((args.length === 1 || (args.length === 2 && args.includes('--json'))) &&
      args.some((arg) => arg === '-V' || arg === '--version')) {
    writeVersion(args.includes('--json'));
    return 0;
  }

  if (first === '--wasm-abi-info') {
    stdout.write(`${JSON.stringify((await Module.load()).abiInfo())}\n`);
    return 0;
  }
  if (first === '--wasm-self-test') {
    stdout.write(`${JSON.stringify(await (await Module.load()).selfTest())}\n`);
    return 0;
  }

  installSignals();
  const module = await Module.load();
  presentationModule = module;
  const presentation = await module.parseCLI('@presentation', args);
  configurePresentation(presentation);
  if (!presentation.ok) { diagnostic(presentation.error.code, presentation.error.message); return 2; }
  args = presentation.args;
  if (presentation.earlyAction === 'version') {
    writeVersion(jsonMode);
    return 0;
  }
  const helpData = await module.parseCLI('@help', ['--output=json']);
  const commands = JSON.parse(helpData.help).commands.map((command) => command.name);
  const showHelp = async (topic) => {
    if (topic && topic !== 'do' && !commands.includes(topic)) { diagnostic('CMD_UNKNOWN', `unknown command: ${topic}`); return 2; }
    const help = await module.parseCLI('@help', [topic || '', '--output', outputMode]);
    if (jsonMode) stdout.write(help.help);
    else {
      const lines = help.help.split('\n');
      stdout.write(lines.map((line, i) => styled(i === 0 || line.endsWith(':') ? 'heading' : 'text.primary', line, outputColor)).join('\n'));
    }
    return 0;
  };
  if (presentation.earlyAction === 'help') return showHelp(presentation.helpTopic && presentation.helpTopic !== 'do' && !commands.includes(presentation.helpTopic) ? 'do' : presentation.helpTopic);
  if (args[0] === 'do') {
    const command = args[1];
    if (command === undefined) {
      return showHelp('do');
    }
    if (command === 'help') {
      const inv = await module.parseCLI('help', args.slice(2));
      if (!inv.ok) { diagnostic(inv.error.code, inv.error.message); return 2; }
      return showHelp(inv.args[0] || 'do');
    }
    if (!commands.includes(command)) {
      const inv = await module.parseCLI(command, args.slice(2)); diagnostic(inv.error.code || 'CMD_UNKNOWN', inv.error.message || `unknown command: ${command}`); return 2;
    }
    const inv = { ...await module.parseCLI(command, args.slice(2)), output: presentation.output, json: presentation.json, color: presentation.color, diagnosticFormat: presentation.diagnosticFormat };
    if (!inv.ok) {
      diagnostic(inv.error.code, inv.error.message);
      return 2;
    }
    return dispatch(module, inv);
  }
  const inv = { ...await module.parseCLI('', args), output: presentation.output, json: presentation.json, color: presentation.color, diagnosticFormat: presentation.diagnosticFormat };
  if (!inv.ok) {
    diagnostic(inv.error.code, inv.error.message);
    return 2;
  }
  return dispatch(module, inv, args.length === 0);
}

if (process.argv[1] && existsSync(process.argv[1]) && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  main().then(
    (status) => { process.exitCode = status; },
    (error) => {
      if (interruptedStatus) { process.exitCode = interruptedStatus; return; }
      if (jsonMode) {
        if (error.diagnostics) {
          for (const detail of error.diagnostics) stdout.write(`${JSON.stringify({ schema: 1, type: 'diagnostic', diagnostic: detail })}\n`);
        } else {
          if (lastDiagnostic === null && error.span !== undefined && primarySource) lastDiagnostic = { code: error.code ?? 'HOST_FAIL', severity: 'error', message: error.message, source: primarySource.name, span: error.span };
          diagnostic(error.code ?? 'HOST_FAIL', error.message);
        }
      } else {
        if (error.diagnostics) {
          for (const detail of error.diagnostics) stderr.write(renderDiagnostic(detail, primarySource, 80));
          process.exitCode = 1;
          return;
        }
        const detail = error.diagnostics?.[0] ?? lastDiagnostic ?? { code: error.code ?? 'HOST_FAIL', severity: 'error', message: error.message };
        if (!error.diagnostics && !lastDiagnostic && error.span !== undefined && primarySource) { detail.source = primarySource.name; detail.span = error.span; }
        stderr.write(renderDiagnostic(detail, primarySource, 80));
        if (buildProgress !== null && buildProgress.completed + buildProgress.failed + buildProgress.cancelled !== 0) printSummary();
      }
      process.exitCode = 1;
    },
  );
}
