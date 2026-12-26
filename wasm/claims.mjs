// Locks between processes, for Node, which has no `flock`.
//
// A process claims a file with an entry in the directory `FILE.held`. It makes
// its entry first and looks for others second, so of two that try at once at
// least one sees the other. Entries name their process: those of a process that
// is gone do not count. The kernel knows nothing of this, but on Linux it lists
// the locks of others, which are looked at as well. A native Kame looks for these
// entries in turn (`claimed` in kame/locks.blood); the Go one does not.
import fs from "node:fs";
import os from "node:os";

const quietly = (f) => { try { return f(); } catch { return undefined; } };

/** When a process started, as far as the system tells, or null when it is gone. */
function birthOf(pid) {
  if (process.platform === "linux") {
    const s = quietly(() => fs.readFileSync(`/proc/${pid}/stat`, "latin1"));
    if (s === undefined) return null;
    const f = s.slice(s.lastIndexOf(")") + 2).split(" ");
    return f[0] === "Z" || f[0] === "X" ? null : f[19];
  }
  try { process.kill(pid, 0); } catch (e) { if (e.code === "ESRCH") return null; }
  return "0";
}

function isLive(entry, name) {
  const [pid, birth] = name.split("-");
  if (birthOf(Number(pid)) !== birth) return false;
  if (birth !== "0") return true;
  // The number may be that of another process since the system started again.
  const made = quietly(() => fs.statSync(entry).mtimeMs);
  return made !== undefined && made > Date.now() - os.uptime() * 1000 - 5000;
}

const devices = new Map();

/** The device of an open file as /proc/locks writes it; `stat` differs on btrfs. */
function deviceOf(fd) {
  const id = /^mnt_id:\s*(\d+)/m.exec(quietly(() => fs.readFileSync(`/proc/self/fdinfo/${fd}`, "latin1")) ?? "")?.[1];
  if (id && !devices.has(id)) for (const line of (quietly(() => fs.readFileSync("/proc/self/mountinfo", "latin1")) ?? "").split("\n")) {
    const f = line.split(" ");
    if (f.length > 2) devices.set(f[0], f[2].split(":").map((n) => Number(n).toString(16).padStart(2, "0")).join(":"));
  }
  return devices.get(id);
}

// Whoever holds one of these has written its name there, and removes it after.
const SIGNED = /\/\.kame\/(outputs|cache)\/locks\/[^/]+$/;

/** The process whose `flock` on an open file is in the way: 0 for none, -1 when it has no number here. */
export function lockedBy(fd, shared, file = "") {
  if (process.platform !== "linux" || fd === undefined || fd < 0) return 0;
  // All processors have to agree before the kernel lists its locks: about 2 ms.
  if (SIGNED.test(file) && quietly(() => fs.fstatSync(fd).size) === 0) return 0;
  const all = quietly(() => fs.readFileSync("/proc/locks", "latin1"));
  if (!all?.includes("FLOCK")) return 0;
  const place = `${deviceOf(fd)}:${quietly(() => fs.fstatSync(fd, { bigint: true }).ino)}`;
  for (const line of all.split("\n")) {
    const m = /^\d+: FLOCK +\S+ +(READ|WRITE) +(-?\d+) +(\S+)/.exec(line);
    if (m && m[3] === place && !(shared && m[1] === "READ")) return Number(m[2]) || -1;
  }
  return 0;
}

export class Claims {
  #own = `${process.pid}-${birthOf(process.pid) ?? "0"}`;
  #held = new Map();

  /** Whether another process has an entry in the way; removes those of the dead. */
  #taken(dir, shared) {
    for (const s of quietly(() => fs.readdirSync(dir)) ?? []) {
      if (s.startsWith(`${this.#own}-`) || (shared && s.endsWith("-s"))) continue;
      if (isLive(`${dir}/${s}`, s)) return true;
      quietly(() => fs.unlinkSync(`${dir}/${s}`));
    }
    return false;
  }

  /** Claims `file`, open as `fd`, for itself unless `shared`: false when another process has it. */
  take(file, shared, fd) {
    const mode = shared ? "s" : "x";
    const before = this.#held.get(file);
    if (before === mode) return true;
    const dir = `${file}.held`;
    const entry = `${dir}/${this.#own}-${mode}`;
    // Those that wait should not keep the next one out with entries of theirs.
    if (this.#taken(dir, shared) || lockedBy(fd, shared, file)) return false;
    // The last one to leave removes the directory, maybe just now.
    for (let k = 0; ; k++) {
      try {
        try { fs.mkdirSync(dir); } catch (e) { if (e.code !== "EEXIST") throw e; }
        fs.closeSync(fs.openSync(entry, "w"));
        break;
      } catch (e) {
        // Windows refuses names that are just being removed. Where nothing may
        // be written at all, there is nothing to guard either.
        const passing = e.code === "ENOENT" || process.platform === "win32";
        if (!passing) return true;
        if (k === 100) return false;
      }
    }
    if (this.#taken(dir, shared) || lockedBy(fd, shared, file)) {
      quietly(() => fs.unlinkSync(entry));
      if (!before) quietly(() => fs.rmdirSync(dir));
      return false;
    }
    if (before) quietly(() => fs.unlinkSync(`${dir}/${this.#own}-${before}`));
    this.#held.set(file, mode);
    return true;
  }

  /** The number of another process that has `file`, or 0. */
  ownerOf(file, fd) {
    const dir = `${file}.held`;
    const names = quietly(() => fs.readdirSync(dir)) ?? [];
    return Number(names.find((s) => !s.startsWith(`${this.#own}-`) && isLive(`${dir}/${s}`, s))?.split("-")[0] ?? Math.max(lockedBy(fd, false), 0));
  }

  drop(file) {
    const mode = this.#held.get(file);
    if (!mode) return;
    this.#held.delete(file);
    quietly(() => fs.unlinkSync(`${file}.held/${this.#own}-${mode}`));
    quietly(() => fs.rmdirSync(`${file}.held`));
  }
}
