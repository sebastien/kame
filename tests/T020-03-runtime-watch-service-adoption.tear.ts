import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { spawn, type ChildProcess } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const KAME = process.env.KAME_BIN ?? fileURLToPath(new URL("../dist/kame", import.meta.url));

type Act =
  | { op: "start"; args: string[] }
  | { op: "write"; path: string; content: string }
  | { op: "waitIdle"; cycle: number; timeoutMs?: number }
  | { op: "status"; pidPath: string; textPath: string };

interface Reply { ok?: boolean; alive?: boolean; text?: string; }

interface App {
  root: string;
  dir: string;
  proc: ChildProcess | null;
  out: string;
  err: string;
}

function delay(ms: number) { return new Promise<void>((resolve) => setTimeout(resolve, ms)); }
function ended(p: ChildProcess) { return p.exitCode !== null || p.signalCode !== null; }
function running(pid: number) {
  try {
    const stat = fs.readFileSync(`/proc/${pid}/stat`, "utf8");
    const state = stat.slice(stat.lastIndexOf(")") + 2).trim().split(/\s+/)[0];
    return state !== "Z" && state !== "X";
  } catch { return false; }
}
function readEvents(app: App): any[] {
  if (!fs.existsSync(app.out)) return [];
  const text = fs.readFileSync(app.out, "utf8");
  const lines = text.split("\n");
  if (!text.endsWith("\n")) lines.pop();
  const out: any[] = [];
  for (const line of lines) {
    if (!line.trim()) continue;
    try { out.push(JSON.parse(line)); } catch {}
  }
  return out;
}
async function cleanup(app: App) {
  const p = app.proc;
  if (p && !ended(p)) {
    const done = new Promise<void>((resolve) => p.once("exit", () => resolve()));
    try { p.kill("SIGINT"); } catch {}
    await Promise.race([done, delay(900)]);
    if (!ended(p)) {
      try { process.kill(-p.pid!, "SIGKILL"); } catch {}
      try { p.kill("SIGKILL"); } catch {}
      await Promise.race([done, delay(300)]);
    }
  }
  for (const name of ["pid", "pids"]) {
    const f = path.join(app.dir, name);
    if (!fs.existsSync(f)) continue;
    for (const token of fs.readFileSync(f, "utf8").split(/\s+/)) {
      const pid = Number(token);
      if (Number.isInteger(pid) && pid > 1) { try { process.kill(pid, "SIGKILL"); } catch {} }
    }
  }
  fs.rmSync(app.root, { recursive: true, force: true });
}

const initial =
  'service s : ; {shell = "sh", stop = {grace-ms = 50}}\n' +
  "\tprintf x >> starts\n" +
  "\techo $$ > pid\n" +
  "\twhile :; do sleep 1; done\n" +
  'run : s ; {shell = "sh"}\n' +
  "\ttrue\n";

const watch = {
  kind: "tear-host" as const,
  open(): App {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), "kame-tear-w-"));
    const dir = path.join(root, "project");
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, "Makefile.km"), initial);
    return { root, dir, proc: null, out: path.join(root, "events.jsonl"), err: path.join(root, "stderr.log") };
  },
  async act(a: App, action: Act): Promise<Reply> {
    if (action.op === "start") {
      const outFd = fs.openSync(a.out, "w");
      const errFd = fs.openSync(a.err, "w");
      const proc = spawn(KAME, ["-C", a.dir, "--json", ...action.args], {
        cwd: a.dir, env: process.env, detached: true, stdio: ["ignore", outFd, errFd],
      });
      proc.on("error", () => {});
      fs.closeSync(outFd);
      fs.closeSync(errFd);
      a.proc = proc;
      return {};
    }
    if (action.op === "write") {
      fs.writeFileSync(path.join(a.dir, action.path), action.content);
      return {};
    }
    if (action.op === "waitIdle") {
      const deadline = Date.now() + (action.timeoutMs ?? 4000);
      while (Date.now() < deadline) {
        if (readEvents(a).some((e) => e.type === "watch-idle" && (e.cycle ?? 0) >= action.cycle)) return { ok: true };
        await delay(15);
      }
      return { ok: false };
    }
    if (action.op === "status") {
      const pid = Number(fs.readFileSync(path.join(a.dir, action.pidPath), "utf8").trim().split(/\s+/)[0]);
      const text = fs.readFileSync(path.join(a.dir, action.textPath), "utf8").trim();
      return { alive: running(pid), text };
    }
    return {};
  },
  observe(_a: App) { return {}; },
  async close(a: App) { await cleanup(a); },
};

const ACTIONS: Act[] = [
  { op: "start", args: ["--watch=50", "run"] },
  { op: "waitIdle", cycle: 1 },
  { op: "write", path: "Makefile.km", content: initial + "# unrelated edit\n" },
  { op: "waitIdle", cycle: 2 },
  { op: "status", pidPath: "pid", textPath: "starts" },
];

interface State { step: number; }

export default test<Act, State, { watch: typeof watch }>({
  id: "T020-03-runtime-watch-service-adoption",
  maxSteps: ACTIONS.length,
  hosts: { watch },
  state: () => ({ step: 0 }),
  choices(w): Choice<Act>[] {
    const next = ACTIONS[w.state.step];
    return next ? [choice<Act>(next)] : [];
  },
  act(w, a) { w.hosts.watch.send(a); },
  reply(w, sent, reply) {
    const at = w.state.step;
    w.state.step += 1;
    const r = reply as Reply;
    if (at === 1 || at === 3) assert(r.ok === true, "watch-cycle-settled", JSON.stringify(r));
    if (at === 4) {
      assert(
        r.alive === true && r.text === "x",
        "unchanged-service-adopted-across-source-reload",
        `alive=${JSON.stringify(r.alive)} starts=${JSON.stringify(r.text)}`,
      );
    }
  },
});
