// A small Unix for `kame.wasm`: processes, `fork`, pipes, files, signals.
//
// Every process is an instance of the module with a memory of its own. A call
// that has to wait saves its stack in that memory (binaryen's asyncify), gives
// way to the others, and is asked again later. `fork` copies the memory, and
// both copies return from the call. External programs are real ones; pipes are
// FIFOs without a name, so programs inherit them as usual.
//
// Windows has neither FIFOs nor open directories. There pipes are kept here and
// passed on to programs piece by piece; `KAME_WASM_PORTABLE=1` does so anywhere.

import fs from "node:fs";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import tty from "node:tty";
import { spawn, spawnSync } from "node:child_process";
import * as windows from "./windows.mjs";
import { Claims } from "./claims.mjs";

// The module counts errors, flags and signals as macOS does.
const ERRORS = { EAGAIN: 35, ENOTSUP: 45, EOPNOTSUPP: 45, ELOOP: 62, ENAMETOOLONG: 63, ENOTEMPTY: 66, ENOSYS: 78 };
const SIGNALS = { 17: "SIGSTOP", 18: "SIGTSTP", 19: "SIGCONT", 30: "SIGUSR1", 31: "SIGUSR2" };
const FLAGS = [[4, "O_NONBLOCK"], [8, "O_APPEND"], [0x100, "O_NOFOLLOW"], [0x200, "O_CREAT"], [0x400, "O_TRUNC"], [0x800, "O_EXCL"], [0x100000, "O_DIRECTORY"]];
const C = fs.constants;
const WINDOWS = process.platform === "win32";
const PORTABLE = WINDOWS || process.env.KAME_WASM_PORTABLE === "1";
const LINUX = process.platform === "linux" && !PORTABLE;
const TEMP = WINDOWS ? os.tmpdir() : "";
const toHost = (s) => (WINDOWS ? windows.toHost(s, TEMP) : s);
const toModule = (s) => (WINDOWS ? windows.toModule(s) : s);

// Room for saved stacks: the far end of the module's own stack.
const SAVED = 1024, SAVED_END = 1024 * 1024;
const CHUNK = 65536;
// Writes up to this size are never split, as POSIX has it.
const WHOLE = 4096;
const SHARE = 20;

// Calls that may wait: the Kamefile tells binaryen the same names.
const GIVES_WAY = new Set("host_read host_write poll host_wait nanosleep flock fcntl sigwait open openat host_clock sigpending".split(" "));

const WAIT = Symbol("wait"), FORK = Symbol("fork");

class Exit { constructor(status, signal = 0) { this.status = status; this.signal = signal; } }

const broken = () => Object.assign(new Error("no reader"), { code: "EPIPE", errno: 32 });
// Windows numbers its errors otherwise; the names are the same.
const errorOf = (e) => ERRORS[e.code] ?? (WINDOWS ? os.constants.errno[e.code] ?? 5 : e.errno ? Math.abs(e.errno) : 5);
const signalName = (n) => SIGNALS[n] ?? Object.entries(os.constants.signals).find(([, v]) => v === n)?.[0] ?? n;
const quietly = (f) => { try { return f(); } catch { return undefined; } };

export function run(module, argv, env = process.env) {
  const procs = new Map();
  let nextPid = 1 << 23, idle = 0, timer = null, fifoDir = null, fifoCount = 0, done = false;
  const names = WebAssembly.Module.imports(module).map((x) => x.name);
  const spare = [], fifos = [], pumps = new Set(), feeds = new Set(), held = new Set(), locks = [], claims = new Claims();

  // -------------------------------------------------------------------------
  // Open files

  function describe(fd, kind, more = {}) { return { fd, kind, refs: 0, pos: null, moved: null, ahead: null, eof: false, nonblock: false, file: null, ...more }; }

  /** Where the system has a file that is not positioned here, or null. */
  function offsetOf(d) {
    if (!LINUX) return d.moved;
    const m = /^pos:\s*(\d+)/m.exec(quietly(() => fs.readFileSync(`/proc/self/fdinfo/${d.fd}`, "latin1")) ?? "");
    return m ? Number(m[1]) : null;
  }

  /** Moves the system's position of a file forward to the one kept here. */
  function advance(d) {
    const at = offsetOf(d);
    if (at === null || at > d.pos) return false;
    const skip = Buffer.alloc(Math.min(d.pos - at, CHUNK));
    for (let left = d.pos - at; left > 0;) {
      const n = quietly(() => fs.readSync(d.fd, skip, 0, Math.min(left, skip.length), null));
      if (n === undefined) return false;
      if (n === 0) break;
      left -= n;
    }
    d.pos = null;
    return true;
  }

  // Node cannot seek. A program must continue where the module stopped, and the
  // module where the program did, so the file is opened again and read up to there.
  function settle(d) {
    if (d.pos === null || d.kind !== "file" || !LINUX || advance(d)) return;
    const how = parseInt(/^flags:\s*(\d+)/m.exec(fs.readFileSync(`/proc/self/fdinfo/${d.fd}`, "latin1"))[1], 8);
    if ((how & 3) === C.O_WRONLY) return;
    const fd = fs.openSync(`/proc/self/fd/${d.fd}`, how & (3 | C.O_APPEND));
    const skip = Buffer.alloc(CHUNK);
    for (let left = d.pos; left > 0;) { const n = fs.readSync(fd, skip, 0, Math.min(left, CHUNK), null); if (n === 0) break; left -= n; }
    if (d.fd > 2) fs.closeSync(d.fd);
    d.fd = fd;
    d.pos = null;
  }

  function kindOf(fd) {
    const st = fs.fstatSync(fd);
    if (st.isFIFO()) return "pipe";
    if (st.isSocket()) return "socket";
    if (st.isCharacterDevice() && tty.isatty(fd)) return "tty";
    return "file";
  }

  function standard(fd) {
    let kind;
    // Some descriptors of Windows can be used, but not asked about.
    try { kind = kindOf(fd); } catch (e) { if (!WINDOWS || e.code === "EBADF") return null; kind = fd === 0 ? "pipe" : "file"; }
    const d = describe(fd, kind);
    if (PORTABLE && fd === 0 && kind !== "file") d.kind = "socket";
    // A second description, so that waiting here does not change the first.
    else if (fd === 0 && (kind === "pipe" || kind === "tty")) {
      d.quick = quietly(() => fs.openSync(LINUX ? `/proc/self/fd/${fd}` : `/dev/fd/${fd}`, C.O_RDONLY | C.O_NONBLOCK | (C.O_NOCTTY ?? 0)));
      if (d.quick === undefined) d.kind = "socket";
    }
    // Time limits and signals still count while nobody reads the output.
    else if (!WINDOWS && fd > 0 && kind === "socket") d.sink = newSink(d);
    else if (!WINDOWS && fd > 0 && kind === "pipe") d.quick = quietly(() => fs.openSync(LINUX ? `/proc/self/fd/${fd}` : `/dev/fd/${fd}`, C.O_WRONLY | C.O_NONBLOCK));
    // The file goes on where this invocation stopped, not where it had read to.
    if (LINUX && fd === 0 && kind === "file" && fs.fstatSync(fd).isFile()) d.borrowed = true;
    d.refs = 1;
    return d;
  }

  /** Writes to a socket without stopping everything until it is read. */
  function newSink(d) {
    return quietly(() => {
      const s = new net.Socket({ fd: d.fd, readable: false, writable: true });
      s.on("error", () => { d.lost = true; wake(); });
      return s;
    });
  }

  /** One part at a time is on its way; `leave` waits for the last one. */
  function writeSink(d, buf) {
    if (d.lost) throw broken();
    // A socket that is not ready still has room for a last short message.
    const full = d.sink.writableLength > 0;
    if (full && !(d.stuck && buf.length <= WHOLE && d.sink.writableLength < 2 * CHUNK)) return WAIT;
    const n = Math.min(buf.length, CHUNK);
    d.stuck = full;
    if (n) d.sink.write(Buffer.from(buf.subarray(0, n)), wake);
    return n;
  }

  function release(d) {
    if (--d.refs > 0) return;
    unlock(d);
    if (d.pipe) d.pipe[d.side]--;
    if (d.kind === "memory" && !d.pipe.readers && !d.pipe.reading.size) for (const x of d.pipe.sources) x.destroy();
    for (const w of d.watching?.values() ?? []) w.close();
    if (d.fd > 2) quietly(() => fs.closeSync(d.fd));
    if (d.quick !== undefined && d.quick !== d.fd) quietly(() => fs.closeSync(d.quick));
  }

  function newFifo() {
    if (fifos.length === 0) {
      fifoDir ??= fs.mkdtempSync(path.join(os.tmpdir(), "kame-wasm-"));
      const names = Array.from({ length: fifoCount ? 32 : 8 }, () => path.join(fifoDir, `p${fifoCount++}`));
      const tool = ["/usr/bin/mkfifo", "/bin/mkfifo"].find((p) => fs.existsSync(p)) ?? "mkfifo";
      if (spawnSync(tool, ["-m", "600", ...names], { stdio: "ignore" }).status !== 0) return null;
      fifos.push(...names);
    }
    return fifos.pop();
  }

  function newPipe() {
    if (PORTABLE) {
      const pipe = { readers: 1, writers: 1, reading: new Set(), writing: new Set(), sources: new Set(), parts: [], size: 0 };
      return [pipe.reader = describe(-1, "memory", { pipe, side: "readers" }), describe(-1, "memory", { pipe, side: "writers" })];
    }
    const name = newFifo();
    if (!name) return null;
    const quickRead = fs.openSync(name, C.O_RDONLY | C.O_NONBLOCK);
    const quickWrite = fs.openSync(name, C.O_WRONLY | C.O_NONBLOCK);
    const pipe = { readers: 1, writers: 1, reading: new Set(), writing: new Set(), looked: 0 };
    const reader = pipe.reader = describe(fs.openSync(name, C.O_RDONLY), "pipe", { quick: quickRead, pipe, side: "readers" });
    const writer = describe(fs.openSync(name, C.O_WRONLY), "pipe", { quick: quickWrite, pipe, side: "writers" });
    fs.unlinkSync(name);
    return [reader, writer];
  }

  /** Takes what a pipe kept here holds. */
  function take(d, buf) {
    const q = d.pipe;
    if (q.size === 0) {
      if (q.writers || q.writing.size) return WAIT;
      d.eof = true;
      return 0;
    }
    let n = 0;
    while (n < buf.length && q.parts.length) {
      const k = q.parts[0].copy(buf, n);
      n += k;
      if (k < q.parts[0].length) q.parts[0] = q.parts[0].subarray(k); else q.parts.shift();
    }
    q.size -= n;
    if (q.size < CHUNK) for (const x of q.sources) if (x.isPaused()) x.resume();
    return n;
  }

  function give(q, buf) {
    if (!q.readers && !q.reading.size) throw broken();
    const room = CHUNK - q.size;
    if (room <= 0 || (buf.length <= WHOLE && room < buf.length)) return WAIT;
    const n = Math.min(room, buf.length);
    if (n) q.parts.push(Buffer.from(buf.subarray(0, n)));
    q.size += n;
    return n;
  }

  const isAhead = (d) => Boolean(d.ahead || d.apart?.length);

  const isFull = (d) => d.apart !== undefined && d.apart.reduce((n, b) => n + b.length, 0) >= CHUNK;

  /** Reads what is in a pipe now apart from what comes later: false when that is too much. */
  function collect(q) {
    const d = q.reader;
    d.apart ??= [];
    if (isFull(d)) return false;
    if (d.eof) return true;
    const buf = Buffer.alloc(CHUNK);
    const n = d.kind === "memory" ? take(d, buf) : quietly(() => fs.readSync(d.quick, buf, 0, CHUNK, null)) ?? 0;
    if (n !== WAIT && n > 0) d.apart.push(buf.subarray(0, n));
    return true;
  }

  /** Reads into `buf`; WAIT when nothing is there yet. */
  function readFrom(d, buf) {
    if (d.ahead) {
      const n = Math.min(d.ahead.length, buf.length);
      d.ahead.copy(buf, 0, 0, n);
      d.ahead = n < d.ahead.length ? d.ahead.subarray(n) : null;
      return n;
    }
    if (buf.length === 0) return 0;
    if (d.apart?.length) {
      d.ahead = d.apart.shift();
      return readFrom(d, buf);
    }
    if (d.eof) return 0;
    if (d.kind === "memory") return take(d, buf);
    if (d.kind === "changes") return WAIT;
    if (d.kind === "dir") throw Object.assign(new Error("a directory"), { code: "EISDIR", errno: 21 });
    if (d.kind === "file") {
      if (d.borrowed && d.pos === null) d.pos = offsetOf(d);
      const n = fs.readSync(d.fd, buf, 0, buf.length, d.pos);
      if (d.pos !== null) d.pos += n;
      else if (d.moved !== null) d.moved += n;
      return n;
    }
    if (d.kind === "socket") {
      if (!d.asked) {
        d.asked = true;
        const got = Buffer.alloc(CHUNK);
        fs.read(d.fd, got, 0, CHUNK, null, (e, n) => {
          d.asked = false;
          if (e?.code === "EAGAIN") return wake();
          if (e || n === 0) d.eof = true; else d.ahead = got.subarray(0, n);
          wake();
        });
      }
      return WAIT;
    }
    try {
      const n = fs.readSync(d.quick ?? d.fd, buf, 0, buf.length, null);
      if (n === 0 && d.kind === "pipe") d.eof = true;
      return n;
    } catch (e) {
      if (e.code === "EAGAIN") return WAIT;
      if (e.code === "EIO" || e.code === "EOF") return 0;
      throw e;
    }
  }

  function writeTo(d, buf) {
    if (d.sink) return writeSink(d, buf);
    // Each write is read on its own, as from a pipe of Linux with O_DIRECT.
    if (d.packets && d.pipe.readers && !d.pipe.reading.size) {
      if (!collect(d.pipe)) return WAIT;
      if (buf.length) d.pipe.reader.apart.push(Buffer.from(buf));
      return buf.length;
    }
    if (d.kind === "memory") return give(d.pipe, buf);
    if (d.pos !== null) {
      const n = fs.writeSync(d.fd, buf, 0, buf.length, d.pos);
      d.pos += n;
      return n;
    }
    try {
      const n = fs.writeSync(d.quick ?? d.fd, buf, 0, buf.length, null);
      d.full = 0;
      if (d.moved !== null) d.moved += n;
      return n;
    } catch (e) {
      if (e.code === "EAGAIN") { d.full = performance.now(); return WAIT; }
      throw e;
    }
  }

  /** What `poll` reports of a descriptor. */
  function readiness(d, events) {
    let got = 0;
    // A full pipe is worth another try after a moment.
    if (events & 4 && !(d.sink?.writableLength > 0) && !(d.packets && isFull(d.pipe.reader)) && !(d.kind === "memory" && CHUNK - d.pipe.size < WHOLE) && !(d.full && performance.now() - d.full < 1)) got |= 4;
    if (d.side === "writers") return got | (d.pipe.readers === 0 && !isRead(d.pipe, d.quick) ? 8 : 0);
    if (!(events & 1)) return got | (d.eof || (d.side && d.pipe.writers === 0 && d.pipe.writing.size === 0) ? 16 : 0);
    if (d.kind === "file") return got | 1;
    if (!d.ahead && !d.eof) {
      const buf = Buffer.alloc(CHUNK);
      const n = readFrom(d, buf);
      if (n !== WAIT && n > 0) d.ahead = buf.subarray(0, n);
      if (n === 0 && d.kind === "tty") return got | 1;
    }
    return got | (d.ahead ? 1 : d.eof ? 16 : 0);
  }

  // -------------------------------------------------------------------------
  // Processes

  class Proc {
    constructor(parent) {
      this.pid = parent ? nextPid++ : process.pid;
      this.parent = parent;
      this.group = parent ? parent.group : this.pid;
      this.cwd = parent ? parent.cwd : process.cwd();
      this.fds = new Map();
      // Descriptors that programs inherit under their own number.
      this.shared = parent ? new Set(parent.shared) : new Set();
      this.held = parent ? new Set(parent.held) : new Set();
      this.ignored = parent ? new Set(parent.ignored) : new Set();
      this.pending = new Set();
      this.listed = [];
      this.ended = null;
      this.ask = null;
      this.result = 0;
      this.rewinding = false;
      procs.set(this.pid, this);
      if (parent) for (const [k, d] of parent.fds) { d.refs++; this.fds.set(k, d); }
      // A finished process leaves its memory to one of the same size.
      const k = parent ? spare.findIndex((x) => x.e.memory.buffer.byteLength === parent.mem.length) : -1;
      this.place = k < 0 ? { proc: this } : spare.splice(k, 1)[0];
      this.place.proc = this;
      if (k < 0) {
        const imports = { env: {} };
        for (const name of names) imports.env[name] = enter(this.place, name);
        this.place.e = new WebAssembly.Instance(module, imports).exports;
      }
      this.e = this.place.e;
    }

    get mem() {
      const b = this.e.memory.buffer;
      if (this.seen !== b) { this.seen = b; this.bytes = Buffer.from(b); this.view = new DataView(b); }
      return this.bytes;
    }
    get data() { this.mem; return this.view; }

    fail(code) {
      this.data.setInt32(this.e.__errno_location(), code, true);
      this.lastError = code;
      return -1;
    }

    /** Runs until the process waits or ends. */
    go(first) {
      this.since = performance.now();
      try {
        if (first) this.e.__wasm_call_ctors?.();
        else {
          this.rewinding = true;
          this.e.asyncify_start_rewind(SAVED);
        }
        const status = this.e.main(0, 0);
        if (this.e.asyncify_get_state() !== 1) return this.end(status & 255, 0);
        this.e.asyncify_stop_unwind();
        if (this.ask === FORK) this.fork();
      } catch (e) {
        if (e instanceof Exit) return this.end(e.status, e.signal);
        if (e instanceof RangeError) {
          quietly(() => fs.writeSync(2, "error[EVAL_DEPTH]: evaluation depth limit exceeded\n"));
          return this.end(1, 0);
        }
        quietly(() => fs.writeSync(2, `kame: ${e.stack ?? e}\n`));
        this.end(134, 0);
      }
    }

    fork() {
      const child = new Proc(this);
      const pages = (this.mem.length - child.mem.length) / 65536;
      if (pages > 0) child.e.memory.grow(pages);
      // What lies between the saved stack and the top of the stack is not used.
      const m = this.mem;
      child.mem.set(m.subarray(0, this.data.getInt32(SAVED, true)));
      child.mem.set(m.subarray(this.stack & ~15, m.length), this.stack & ~15);
      child.stack = this.stack;
      child.ready(0);
      this.ready(child.pid);
    }

    ready(result) {
      this.ask = null;
      this.result = result;
      queue.push(this);
    }

    signal(sig) {
      if (this.ended) return;
      if (sig !== 9 && this.held.has(sig)) { this.pending.add(sig); return; }
      if (sig === 0 || (sig !== 9 && this.ignored.has(sig)) || [16, 17, 18, 19, 20, 28].includes(sig)) return;
      this.end(0, sig);
    }

    end(status, signal) {
      if (this.ended) return;
      this.ended = { status, signal };
      this.ask = null;
      // Stopped because its output did not get out.
      if (signal) for (const d of this.fds.values()) if (d.waiter === this && d.sink.writableLength > 0) d.stuck = true;
      for (const d of this.fds.values()) release(d);
      this.fds.clear();
      unlock(this);
      // Nobody waits for the children of a process that is gone.
      for (const p of procs.values()) if (p.parent === this) { p.parent = null; if (p.ended) procs.delete(p.pid); }
      if (!this.parent) procs.delete(this.pid);
      if (this === root) return finish(status, signal);
      if (spare.length < 4) spare.push(this.place);
    }

    at(k) {
      const d = this.fds.get(k);
      if (!d) throw Object.assign(new Error("bad descriptor"), { code: "EBADF", errno: 9 });
      return d;
    }

    add(d) {
      let k = 0;
      while (this.fds.has(k)) k++;
      d.refs++;
      this.fds.set(k, d);
      return k;
    }

    text(p) { const m = this.mem; return m.toString("utf8", p, m.indexOf(0, p)); }
    file(p) { return path.resolve(this.cwd, toHost(this.text(p))); }
    /** A name inside an open directory. */
    inside(dir, p) {
      const name = this.text(p);
      if (dir === -2 || name.startsWith("/")) return path.resolve(this.cwd, toHost(name));
      const d = this.at(dir);
      return LINUX ? `/proc/self/fd/${d.fd}/${name}` : path.join(d.file, toHost(name));
    }
  }

  /** The function behind an import: calls, waits, forks. */
  function enter(place, name) {
    const call = calls[name];
    if (!call) return () => { throw new Error(`the host lacks ${name}`); };
    const wide = WIDE.has(name);
    const answer = (r) => (wide ? BigInt(r) : r);
    return (...args) => {
      const self = place.proc;
      if (self.rewinding) {
        self.e.asyncify_stop_rewind();
        self.rewinding = false;
        self.e.__stack_pointer.value = self.stack;
        return answer(self.result);
      }
      const attempt = () => {
        try { return call(self, ...args); } catch (e) {
          if (e instanceof Exit || !e.code) throw e;
          return self.fail(errorOf(e));
        }
      };
      // Nothing else runs until this process gives way: it has its share.
      const r = GIVES_WAY.has(name) && performance.now() - self.since > SHARE ? WAIT : attempt();
      if (r !== WAIT && r !== FORK) return answer(r);
      self.ask = r === FORK ? FORK : attempt;
      self.stack = self.e.__stack_pointer.value;
      self.data.setInt32(SAVED, SAVED + 8, true);
      self.data.setInt32(SAVED + 4, SAVED_END, true);
      self.e.asyncify_start_unwind(SAVED);
      return answer(0);
    };
  }

  /** Whether a file that may be executed is text without `#!`: Node would run it with `sh`. */
  function isPlainText(file) {
    const head = Buffer.alloc(128);
    const n = quietly(() => {
      fs.accessSync(file, C.X_OK);
      const fd = fs.openSync(file, C.O_RDONLY | C.O_NONBLOCK);
      try { return fs.fstatSync(fd).isFile() ? fs.readSync(fd, head, 0, 128, 0) : undefined; } finally { fs.closeSync(fd); }
    });
    return n !== undefined && !(head[0] === 35 && head[1] === 33) && !head.subarray(0, n).includes(0);
  }

  // An external program is a process too, as far as its parent can tell.
  function program(parent, file, dir, streams, args, vars) {
    const ds = streams.map((k) => parent.at(k));
    const env = {};
    for (const s of vars) { const k = s.indexOf("=", 1); if (k > 0) env[s.slice(0, k)] = s.slice(k + 1); }
    const opened = [];
    // What is in a pipe already is read apart from what the program writes.
    for (const d of new Set(ds)) if (d.packets && d.pipe.readers && !d.pipe.reading.size) collect(d.pipe);
    // Programs get their ends of such pipes from here.
    const relayed = (d) => PORTABLE && (d.kind === "memory" || isAhead(d) || d.asked);
    const stdio = ds.map((d) => {
      if (relayed(d)) return "pipe";
      settle(d);
      if (isAhead(d)) {
        const [reader, writer] = newPipe();
        reader.refs = writer.refs = 1;
        d.refs++;
        opened.push(reader);
        pumps.add({ from: d, to: writer, left: null });
        return reader.fd;
      }
      if (d.pos !== null && d.file) {
        const fd = fs.openSync(LINUX ? `/proc/self/fd/${d.fd}` : d.file, C.O_RDONLY);
        const skip = Buffer.alloc(CHUNK);
        for (let left = d.pos; left > 0;) { const n = fs.readSync(fd, skip, 0, Math.min(left, CHUNK), null); if (n === 0) break; left -= n; }
        opened.push({ fd, refs: 1, kind: "file" });
        return fd;
      }
      d.moved = null;
      return d.fd;
    });
    for (const k of parent.shared) {
      if (k < 3 || !parent.fds.has(k)) continue;
      while (stdio.length < k) stdio.push("ignore");
      settle(parent.fds.get(k));
      stdio[k] = relayed(parent.fds.get(k)) ? "pipe" : parent.fds.get(k).fd;
      ds[k] = parent.fds.get(k);
    }
    const cwd = path.resolve(parent.cwd, toHost(dir));
    if (!WINDOWS && isPlainText(path.resolve(cwd, file))) { for (const d of opened) release(d); return -8; }
    let child;
    if (WINDOWS) {
      file = windows.withEnding(path.resolve(cwd, toHost(file)), (s) => quietly(() => fs.statSync(s).isFile()));
      const how = windows.command(file, args.slice(1), TEMP);
      child = spawn(how.file, how.args, { cwd, env: windows.envOut(env, TEMP), stdio, windowsHide: true, ...how.more });
    } else child = spawn(file, args.slice(1), { cwd, env, stdio, argv0: args[0] });
    child.on("error", () => {});
    for (const d of opened) release(d);
    if (child.pid === undefined) {
      if (!quietly(() => fs.statSync(cwd).isDirectory())) return -2;
      return fs.existsSync(file) ? -13 : -2;
    }
    const p = { pid: child.pid, parent, group: parent.group, ended: null, child, signal(sig) { if (!this.ended) { this.stopping = [2, 9, 15].includes(sig); stopProgram(child.pid, sig); } } };
    // Linux waits for a writer when a FIFO is opened by its number, even after
    // the last one left. One stays until the program has opened it.
    if (LINUX) for (const k of parent.shared) {
      const d = parent.fds.get(k);
      if (d?.side !== "readers") continue;
      const fd = quietly(() => fs.openSync(`/proc/self/fd/${d.quick}`, C.O_WRONLY | C.O_NONBLOCK));
      if (fd !== undefined) held.add({ fd, name: fs.readlinkSync(`/proc/self/fd/${d.quick}`), p, until: performance.now() + 1000 });
    }
    // Programs hold their ends of pipes as long as they run.
    ds.forEach((d, k) => { if (d && stdio[k] === "pipe") relay(p, d, child.stdio[k], d.side === "writers" || (!d.side && k > 0)); });
    const ends = ds.filter((d) => d?.side && d.kind !== "memory").map((d) => [d.pipe, d.side === "readers" ? "reading" : "writing"]);
    for (const [q, how] of ends) q[how].add(p);
    procs.set(p.pid, p);
    child.on("exit", (code, sig) => {
      for (const [q, how] of ends) q[how].delete(p);
      p.ended = { status: code ?? 0, signal: sig ? os.constants.signals[sig] : 0 };
      if (!p.parent) procs.delete(p.pid);
      wake();
    });
    return p.pid;
  }

  function stopProgram(pid, sig) {
    // Windows stops a program together with those it started, or not at all.
    if (!WINDOWS) quietly(() => process.kill(pid, signalName(sig)));
    else if ([1, 2, 3, 9, 15].includes(sig)) spawnSync("taskkill", ["/pid", String(pid), "/t", "/f"], { stdio: "ignore", windowsHide: true });
  }

  /** Passes data between a descriptor and the stream of a program. */
  function relay(p, d, stream, out) {
    stream.on("error", () => {});
    if (!out) {
      d.refs++;
      d.pipe?.reading.add(stream);
      const x = { d, stream, over: false };
      feeds.add(x);
      stream.on("close", () => { x.over = true; wake(); });
      p.child.on("exit", () => { x.over = true; wake(); });
      return;
    }
    const q = d.pipe;
    q.writing.add(stream);
    q.sources.add(stream);
    stream.on("data", (b) => {
      if (!q.readers && !q.reading.size) return stream.destroy();
      q.parts.push(b);
      q.size += b.length;
      if (q.size >= CHUNK) stream.pause();
      wake();
    });
    stream.on("close", () => { q.writing.delete(stream); q.sources.delete(stream); wake(); });
  }

  /** Gives programs more of their input. */
  function feed() {
    let moved = false;
    for (const x of feeds) {
      while (!x.over && x.stream.writableLength < CHUNK) {
        const buf = Buffer.alloc(CHUNK);
        const n = readFrom(x.d, buf);
        if (n === WAIT) break;
        moved = true;
        if (n === 0) { x.stream.end(); x.over = true; } else x.stream.write(buf.subarray(0, n), () => { if (x.stream.writableLength < CHUNK) wake(); });
      }
      if (!x.over) continue;
      feeds.delete(x);
      x.d.pipe?.reading.delete(x.stream);
      release(x.d);
      moved = true;
    }
    return moved;
  }

  const childrenOf = (pid) => {
    const all = [];
    for (const p of procs.values()) if (p.parent?.pid === pid && !p.ended) all.push(p.pid);
    if (!(procs.get(pid) instanceof Proc) && !WINDOWS) {
      const text = LINUX ? quietly(() => fs.readFileSync(`/proc/${pid}/task/${pid}/children`, "utf8")) : spawnSync("pgrep", ["-P", String(pid)]).stdout?.toString();
      for (const w of (text ?? "").split(/\s+/)) if (w) all.push(Number(w));
    }
    return all;
  };

  /** `fstat`, also of what has no descriptor of the system. */
  function statOf(d) {
    if (d.kind === "dir") return fs.statSync(d.file, { bigint: true });
    if (d.kind !== "memory") try { return fs.fstatSync(d.fd, { bigint: true }); } catch (e) { if (!WINDOWS || d.fd > 2) throw e; }
    if (d.pipe) d.pipe.id ??= BigInt(++fifoCount);
    return { dev: 0n, ino: d.pipe?.id ?? BigInt(-1 - d.fd), nlink: 1n, mode: 0o010600n, uid: 0n, gid: 0n, rdev: 0n, size: 0n, blksize: 4096n, blocks: 0n, atimeNs: 0n, mtimeNs: 0n, ctimeNs: 0n };
  }

  /** `stat` of a name; on Windows also of a program without its ending. */
  function statAt(file, look) {
    if (!WINDOWS) return look(file, { bigint: true });
    const real = windows.withEnding(file, (s) => quietly(() => fs.lstatSync(s)) !== undefined);
    const st = look(real, { bigint: true });
    if (st.isDirectory() || windows.starts(real)) st.mode |= 0o111n;
    st.blksize ??= 4096n;
    st.blocks ??= 0n;
    return st;
  }

  function putStat(p, at, st) {
    const v = p.data;
    for (let k = 0; k < 18; k++) v.setBigInt64(at + k * 8, 0n, true);
    const set = (k, n) => v.setBigInt64(at + k * 8, BigInt.asIntN(64, n), true);
    set(0, st.dev); set(1, st.ino); set(2, st.nlink); set(3, st.mode | (st.uid << 32n)); set(4, st.gid); set(5, st.rdev); set(6, st.size); set(7, st.blksize); set(8, st.blocks);
    set(9, st.atimeNs / 1000000000n); set(10, st.atimeNs % 1000000000n);
    set(11, st.mtimeNs / 1000000000n); set(12, st.mtimeNs % 1000000000n);
    set(13, st.ctimeNs / 1000000000n); set(14, st.ctimeNs % 1000000000n);
    return 0;
  }

  function open(p, file, flags, mode) {
    const own = /^\/dev\/fd\/(\d+)$/.exec(file) ?? { "/dev/stdin": [0, 0], "/dev/stdout": [0, 1], "/dev/stderr": [0, 2] }[file];
    if (own) return p.add(p.at(Number(own[1])));
    let f = flags & 3;
    for (const [bit, name] of FLAGS) if (flags & bit) f |= C[name] ?? 0;
    // Opening a FIFO would stop every process until the other end is there.
    const st = quietly(() => fs.statSync(file));
    if (st?.isFIFO()) {
      let quick;
      try { quick = fs.openSync(file, f | C.O_NONBLOCK); } catch (e) { if (e.code === "ENXIO" && !(flags & 4)) return WAIT; throw e; }
      // Programs get a description that waits, opened while both ends exist.
      const other = (flags & 3) === 0 ? fs.openSync(file, C.O_WRONLY | C.O_NONBLOCK) : null;
      const fd = fs.openSync(file, f);
      if (other !== null) fs.closeSync(other);
      return p.add(describe(fd, "pipe", { file, quick }));
    }
    if (PORTABLE && st?.isDirectory()) return p.add(describe(-1, "dir", { file }));
    const fd = fs.openSync(file, f, mode);
    return p.add(describe(fd, st?.isCharacterDevice() ? kindOf(fd) : "file", { file, moved: flags & 8 ? null : 0 }));
  }

  /** Locks hold between the processes of this host, and with a `file` between hosts. */
  function lock(key, owner, shared, file = null, fd = -1) {
    for (const l of locks) if (l.key === key && l.owner !== owner && !(shared && l.shared)) return false;
    if (file) {
      const now = performance.now();
      if (now < (owner.busy ?? 0)) return false;
      // Two that try at the same time must not do so again.
      if (!claims.take(file, shared, fd)) { owner.busy = now + 5 + Math.random() * 10; return false; }
    }
    for (let k = locks.length; k-- > 0;) if (locks[k].key === key && locks[k].owner === owner) locks.splice(k, 1);
    locks.push({ key, owner, shared, file });
    return true;
  }

  function unlock(owner) {
    for (let k = locks.length; k-- > 0;) {
      const { file } = locks[k];
      if (locks[k].owner !== owner) continue;
      locks.splice(k, 1);
      if (file && !locks.some((l) => l.file === file)) claims.drop(file);
    }
  }

  const fileKey = (d) => { const st = statOf(d); return `${st.dev}:${st.ino}`; };
  const modeAt = (p, at) => (at ? p.data.getUint32(at, true) : 0o666);

  // Calls that answer with 64 bits.
  const WIDE = new Set(["pwrite", "pread", "readlinkat", "readlink", "getcwd", "lseek", "realpath", "host_clock", "host_wait"]);

  const linkText = (p, file, out, room) => {
    const b = WINDOWS ? Buffer.from(toModule(fs.readlinkSync(file))) : fs.readlinkSync(file, { encoding: "buffer" });
    const n = Math.min(b.length, Number(room));
    b.copy(p.mem, out, 0, n);
    return n;
  };
  const putText = (p, out, s) => { const b = Buffer.from(`${s}\0`); b.copy(p.mem, out); return out; };

  const calls = {
    fork: () => FORK,
    host_exit(p, status) { throw new Exit(status & 255); },
    raise(p, sig) { if (p.held.has(sig)) { p.pending.add(sig); return 0; } if (p.ignored.has(sig)) return 0; throw new Exit(0, sig); },
    host_pid: (p) => p.pid,
    host_clock: (p, kind) => (kind ? process.hrtime.bigint() : BigInt(Math.round((performance.timeOrigin + performance.now()) * 1000)) * 1000n),
    nanosleep(p, at) {
      const ms = Number(p.data.getBigUint64(at, true)) * 1000 + Number(p.data.getBigUint64(at + 8, true)) / 1e6;
      p.end_at ??= performance.now() + ms;
      if (performance.now() < p.end_at) return WAIT;
      p.end_at = undefined;
      return 0;
    },

    open: (p, file, flags, more) => open(p, p.file(file), flags, flags & 0x200 ? modeAt(p, more) : 0),
    openat: (p, dir, file, flags, more) => open(p, p.inside(dir, file), flags, flags & 0x200 ? modeAt(p, more) : 0),
    close(p, k) { const d = p.at(k); p.fds.delete(k); p.shared.delete(k); release(d); return 0; },
    dup(p, k) { const to = p.add(p.at(k)); p.shared.add(to); return to; },
    host_pipe(p, at) {
      const both = newPipe();
      if (!both) return 24;
      p.data.setInt32(at, p.add(both[0]), true);
      p.data.setInt32(at + 4, p.add(both[1]), true);
      return 0;
    },
    host_read(p, k, at, n) {
      try { return readFrom(p.at(k), p.mem.subarray(at, at + n)); } catch (e) { if (!e.code) throw e; return -errorOf(e); }
    },
    host_write(p, k, at, n) {
      let d;
      try {
        d = p.at(k);
        const r = writeTo(d, p.mem.subarray(at, at + n));
        if (r === WAIT && d.sink) d.waiter = p;
        return r === WAIT && d.nonblock ? -35 : r;
      } catch (e) {
        if (!e.code) throw e;
        if (e.code === "EPIPE") calls.raise(p, 13);
        return -errorOf(e);
      }
    },
    pread(p, k, at, n, from) { return fs.readSync(p.at(k).fd, p.mem, at, Number(n), Number(from)); },
    pwrite(p, k, at, n, to) { return fs.writeSync(p.at(k).fd, p.mem, at, Number(n), Number(to)); },
    ftruncate(p, k, size) { fs.ftruncateSync(p.at(k).fd, Number(size)); return 0; },
    lseek(p, k, by, whence) {
      const d = p.at(k);
      const base = d.kind !== "file" ? null : whence === 0 ? 0 : whence === 1 ? d.pos ?? offsetOf(d) : fs.fstatSync(d.fd).size;
      if (base === null) return p.fail(29);
      if (base + Number(by) < 0) return p.fail(22);
      return (d.pos = base + Number(by));
    },
    poll(p, at, count, ms) {
      let n = 0;
      for (let k = 0; k < count; k++) {
        const v = p.data, k8 = at + k * 8, fd = v.getInt32(k8, true);
        const got = fd < 0 ? 0 : p.fds.has(fd) ? readiness(p.fds.get(fd), v.getInt16(k8 + 4, true)) : 32;
        p.data.setInt16(k8 + 6, got, true);
        if (got) n++;
      }
      if (n === 0 && ms !== 0 && p.pending.size === 0) {
        if (ms < 0) return WAIT;
        p.end_at ??= performance.now() + ms;
        if (performance.now() < p.end_at) return WAIT;
      }
      // Whoever ends after this knows that the output did not get out.
      if (n === 0) for (let k = 0; k < count; k++) {
        const d = p.fds.get(p.data.getInt32(at + k * 8, true));
        if (d?.sink && p.data.getInt16(at + k * 8 + 4, true) & 4) d.stuck = d.sink.writableLength > 0;
      }
      p.end_at = undefined;
      return n;
    },
    fcntl(p, k, command, more) {
      const d = p.at(k);
      const arg = more ? p.data.getInt32(more, true) : 0;
      if (command === 4) d.nonblock = (arg & 4) !== 0;
      if (command === 4 && arg & 16384 && d.side === "writers") d.packets = true;
      if (command === 9) return lock(`${fileKey(d)}:${p.data.getBigInt64(arg, true)}`, p, false) ? 0 : WAIT;
      return 0;
    },
    flock(p, k, how) {
      const d = p.at(k);
      if (how & 8) { unlock(d); return 0; }
      if (lock(fileKey(d), d, (how & 1) !== 0, d.kind === "file" ? d.file : null, d.fd)) return 0;
      return how & 4 ? p.fail(35) : WAIT;
    },
    fsync(p, k) { const d = p.at(k); if (d.fd >= 0) quietly(() => fs.fsyncSync(d.fd)); return 0; },
    host_owner(p, k) { const d = p.at(k); return d.kind === "file" && d.file ? claims.ownerOf(d.file, d.fd) : 0; },
    // Tells that something changed in a directory. Windows would not let go of
    // directories that are listened to, so there they are looked at instead.
    host_changes: (p) => (PORTABLE ? -1 : p.add(describe(-1, "changes", { watching: new Map() }))),
    host_heed(p, k, file) {
      const d = p.at(k), dir = p.file(file);
      const heard = () => { d.ahead = Buffer.alloc(1); wake(); };
      const w = fs.watch(dir, heard);
      w.on("error", heard);
      d.watching.get(dir)?.close();
      d.watching.set(dir, w);
      return 0;
    },
    host_size(p, k) {
      const d = p.fds.get(k);
      if (!d || !tty.isatty(d.fd)) return 0n;
      const to = d?.fd === 1 ? process.stdout : d?.fd === 2 ? process.stderr : null;
      return to?.columns ? BigInt(to.columns) | (BigInt(to.rows) << 16n) : 0n;
    },
    isatty: (p, k) => ((p.fds.get(k)?.fd ?? -1) >= 0 && tty.isatty(p.fds.get(k).fd) ? 1 : 0),

    fstat: (p, k, st) => putStat(p, st, statOf(p.at(k))),
    fstatat: (p, dir, file, st, flags) => putStat(p, st, statAt(p.inside(dir, file), flags & 32 ? fs.lstatSync : fs.statSync)),
    lstat: (p, file, st) => putStat(p, st, statAt(p.file(file), fs.lstatSync)),
    readlink: (p, file, out, room) => linkText(p, p.file(file), out, room),
    readlinkat: (p, dir, file, out, room) => linkText(p, p.inside(dir, file), out, room),
    realpath(p, file, out) { const s = quietly(() => fs.realpathSync(p.file(file))); return s === undefined ? 0 : putText(p, out, toModule(s)); },
    getcwd: (p, out) => putText(p, out, toModule(p.cwd)),
    chdir(p, file) {
      const to = p.file(file);
      if (!fs.statSync(to).isDirectory()) return p.fail(20);
      p.cwd = fs.realpathSync(to);
      return 0;
    },
    link: (p, from, to) => (fs.linkSync(p.file(from), p.file(to)), 0),
    linkat: (p, from, name, to, other) => (fs.linkSync(p.inside(from, name), p.inside(to, other)), 0),
    rename: (p, from, to) => (fs.renameSync(p.file(from), p.file(to)), 0),
    renameat: (p, from, name, to, other) => (fs.renameSync(p.inside(from, name), p.inside(to, other)), 0),
    unlink: (p, file) => (fs.unlinkSync(p.file(file)), 0),
    unlinkat: (p, dir, file) => (fs.unlinkSync(p.inside(dir, file)), 0),
    mkdir: (p, file, mode) => (fs.mkdirSync(p.file(file), { mode }), 0),
    mkdirat: (p, dir, file, mode) => (fs.mkdirSync(p.inside(dir, file), { mode }), 0),
    rmdir: (p, file) => (fs.rmdirSync(p.file(file)), 0),
    chmod: (p, file, mode) => (fs.chmodSync(p.file(file), mode), 0),
    host_list(p, file) {
      const all = quietly(() => fs.readdirSync(p.file(file), { withFileTypes: true }));
      if (!all) return -1;
      p.listed = all.map((x) => Buffer.from((x.isDirectory() ? "d" : x.isSymbolicLink() ? "l" : "f") + x.name));
      return all.length;
    },
    host_text(p, kind, at, out, room) {
      const b = (kind === 0 ? args : kind === 1 ? vars : p.listed)[at];
      if (!b) return -1;
      if (b.length <= room) b.copy(p.mem, out);
      return b.length;
    },

    host_spawn(p, at, size) {
      const parts = p.mem.toString("utf8", at, at + size).split("\0");
      parts.pop();
      const count = 6 + Number(parts[5]);
      try { return program(p, parts[0], parts[1], parts.slice(2, 5).map(Number), parts.slice(6, count), parts.slice(count)); } catch (e) { if (!e.code) throw e; return -errorOf(e); }
    },
    host_wait(p, pid, options) {
      let any = false;
      for (const c of procs.values()) {
        if (c.parent !== p || (pid > 0 && c.pid !== pid)) continue;
        any = true;
        if (!c.ended) continue;
        procs.delete(c.pid);
        return (BigInt(c.pid) << 32n) | BigInt(c.ended.signal || c.ended.status << 8);
      }
      if (!any) return -10;
      return options & 1 ? 0 : WAIT;
    },
    host_kill(p, pid, sig) {
      const to = pid > 0 ? [procs.get(pid)] : [...procs.values()].filter((x) => x.group === (pid === 0 ? p.group : -pid) && !x.ended);
      if (pid > 0 && !to[0]) {
        if (!quietly(() => process.kill(pid, sig && !WINDOWS ? signalName(sig) : 0))) return -1;
        if (sig && WINDOWS) stopProgram(pid, sig);
        return 0;
      }
      if (to.length === 0) return -1;
      let self = false;
      for (const x of to) if (x === p) self = true; else x.signal(sig);
      return self && sig ? calls.raise(p, sig) : 0;
    },
    setpgid(p, pid, group) {
      const to = pid === 0 ? p : procs.get(pid);
      if (!to) return -1;
      to.group = group === 0 ? to.pid : group;
      return 0;
    },
    host_signal(p, sig, how) { if (how === 1) p.ignored.add(sig); else p.ignored.delete(sig); return 0; },
    sigprocmask(p, how, at) {
      const bits = p.data.getBigUint64(at, true);
      for (let s = 1; s < 64; s++) if ((bits >> BigInt(s - 1)) & 1n) { if (how === 1) p.held.add(s); else p.held.delete(s); }
      for (const s of [...p.pending]) if (!p.held.has(s)) { p.pending.delete(s); calls.raise(p, s); }
      return 0;
    },
    sigpending(p, at) {
      let bits = 0n;
      for (const s of p.pending) bits |= 1n << BigInt(s - 1);
      p.data.setBigUint64(at, bits, true);
      return 0;
    },
    sigwait(p, at, out) {
      const bits = p.data.getBigUint64(at, true);
      for (const s of p.pending) if ((bits >> BigInt(s - 1)) & 1n) { p.pending.delete(s); p.data.setInt32(out, s, true); return 0; }
      return WAIT;
    },
    proc_listchildpids(p, pid, at, size) {
      const all = childrenOf(pid).slice(0, size >> 2);
      all.forEach((k, i) => p.data.setInt32(at + i * 4, k, true));
      return all.length;
    },
    proc_pidpath(p, pid) {
      const x = procs.get(pid);
      if (x) return x.ended ? 0 : 1;
      if (LINUX) { const s = quietly(() => fs.readFileSync(`/proc/${pid}/stat`, "utf8")); return s && !s.includes(") Z ") ? 1 : 0; }
      return quietly(() => process.kill(pid, 0)) ? 1 : 0;
    },
  };

  // -------------------------------------------------------------------------
  // The loop

  const queue = [];

  /** Whether a program or one it started has `name` open `least` times. */
  function opened(pid, name, least) {
    const links = (quietly(() => fs.readdirSync(`/proc/${pid}/fd`)) ?? []).filter((k) => quietly(() => fs.readlinkSync(`/proc/${pid}/fd/${k}`)) === name);
    return links.length >= least || childrenOf(pid).some((k) => opened(k, name, least));
  }

  /** Whether programs still hold the reading end; they may close it early. */
  function isRead(pipe, fd) {
    if (pipe.reading.size === 0) return false;
    if (!LINUX || performance.now() - pipe.looked < 20) return true;
    pipe.looked = performance.now();
    const name = quietly(() => fs.readlinkSync(`/proc/self/fd/${fd}`));
    for (const p of [...pipe.reading]) if (!opened(p.pid, name, 1)) pipe.reading.delete(p);
    return pipe.reading.size > 0;
  }

  function pump() {
    for (const h of held) {
      if (!h.p.ended && performance.now() < h.until && !opened(h.p.pid, h.name, 2)) continue;
      fs.closeSync(h.fd);
      held.delete(h);
    }
    let moved = false;
    for (const x of pumps) {
      try {
        for (;;) {
          if (!x.left) {
            const buf = Buffer.alloc(CHUNK);
            const n = readFrom(x.from, buf);
            if (n === WAIT) break;
            if (n === 0) throw new Exit(0);
            x.left = buf.subarray(0, n);
          }
          const n = writeTo(x.to, x.left);
          if (n === WAIT) break;
          moved = true;
          x.left = n < x.left.length ? x.left.subarray(n) : null;
        }
      } catch {
        pumps.delete(x);
        release(x.from);
        release(x.to);
      }
    }
    return moved;
  }

  function turn() {
    timer = null;
    if (done) return;
    const until = performance.now() + 20;
    for (;;) {
      while (queue.length) { idle = 0; const p = queue.shift(); if (!p.ended) p.go(false); }
      let moved = pump();
      if (feed()) moved = true;
      for (const p of procs.values()) {
        if (!(p instanceof Proc) || typeof p.ask !== "function" || p.ended) continue;
        try {
          const r = p.ask();
          if (r === WAIT) continue;
          p.ready(r);
          moved = true;
        } catch (e) { if (e instanceof Exit) { p.end(e.status, e.signal); moved = true; } else throw e; }
      }
      if (done) return;
      if (!moved && !queue.length) break;
      // Exits of programs are only noticed between turns.
      if (performance.now() > until) return void (timer = setImmediate(turn));
    }
    idle++;
    if (idle < 100) timer = setImmediate(turn); else timer = setTimeout(turn, idle < 1000 ? 1 : idle < 2000 ? 5 : 20);
  }

  function wake() {
    idle = 0;
    if (timer) { clearTimeout(timer); clearImmediate(timer); }
    timer = setImmediate(turn);
  }

  function finish(status, signal) {
    for (const p of procs.values()) if (p instanceof Proc && !p.ended) p.end(0, 9);
    if (fifoDir) quietly(() => fs.rmSync(fifoDir, { recursive: true, force: true }));
    done = true;
    // Programs that were just stopped are gone when this returns.
    if (input?.borrowed && input.pos !== null) advance(input);
    const until = performance.now() + 500;
    const unsent = () => !signal && sinks.some((d) => !d.lost && !d.stuck && d.sink.writableLength > 0);
    const leave = () => (unsent() && !hurry ? setTimeout(leave, 1) : [...procs.values()].some((p) => p.stopping && !p.ended) && performance.now() < until ? setTimeout(leave, 1) : exit(status, signal));
    leave();
  }

  function exit(status, signal) {
    if (signal && !WINDOWS) {
      const name = signalName(signal);
      quietly(() => process.removeAllListeners(name));
      quietly(() => process.kill(process.pid, name));
    }
    const code = signal ? 128 + signal : status;
    // Node waits for its compiler before it exits, for seconds when a large
    // function is being optimized. Another program in its place does not.
    if (process.execve && !WINDOWS && fs.existsSync("/bin/sh")) process.execve("/bin/sh", ["sh", "-c", `exit ${code}`], {});
    process.exit(code);
  }

  const args = argv.map((s) => Buffer.from(s));
  const vars = Object.entries(WINDOWS ? windows.envIn(env) : env).map(([k, v]) => Buffer.from(`${k}=${v}`));
  const root = new Proc(null);
  for (const k of [0, 1, 2]) { const d = standard(k); if (d) root.fds.set(k, d); }
  const input = root.fds.get(0);
  const sinks = [1, 2].map((k) => root.fds.get(k)).filter((d) => d?.sink);
  let hurry = false;
  // The terminal sends an interrupt to the whole group. A process that started
  // programs is left to a root that heeds signals, which ends them in order.
  process.on("SIGINT", () => {
    hurry = done;
    const all = [...procs.values()];
    const busy = (p) => root.held.has(2) && p !== root && all.some((x) => x.parent === p && !x.ended);
    for (const p of all) if (p instanceof Proc && p.group === root.group && !busy(p)) p.signal(2);
    wake();
  });
  process.on("SIGTERM", () => { hurry = done; root.signal(15); wake(); });
  root.go(true);
  wake();
}
