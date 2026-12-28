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
  | { op: "waitFile"; path: string; equals?: string; timeoutMs?: number }
  | { op: "waitIdle"; cycle: number; timeoutMs?: number };

interface Reply { ok?: boolean; content?: string; }

interface App {
  root: string;
  dir: string;
  proc: ChildProcess | null;
  out: string;
  err: string;
}

function delay(ms: number) { return new Promise<void>((resolve) => setTimeout(resolve, ms)); }
function ended(p: ChildProcess) { return p.exitCode !== null || p.signalCode !== null; }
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
  fs.rmSync(app.root, { recursive: true, force: true });
}

const initial = {
  input: "i",
  "order-src": "o1",
  "Makefile.km":
    './ordered : ./order-src ; {shell = "sh"}\n' +
    "\tcat ./order-src > ./ordered\n" +
    'cached c : ./input | ./ordered ; {shell = "sh"}\n' +
    "\tprintf x >> runs\n" +
    'run : c ; {shell = "sh"}\n' +
    "\ttrue\n",
};

const watch = {
  kind: "tear-host" as const,
  open(): App {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), "kame-tear-w-"));
    const dir = path.join(root, "project");
    fs.mkdirSync(dir, { recursive: true });
    for (const [rel, content] of Object.entries(initial)) fs.writeFileSync(path.join(dir, rel), content);
    return { root, dir, proc: null, out: path.join(root, "events.jsonl"), err: path.join(root, "stderr.log") };
  },
  async act(a: App, action: Act): Promise<Reply> {
    const file = path.join(a.dir, "path" in action ? action.path : "");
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
      fs.writeFileSync(file, action.content);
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
    if (action.op === "waitFile") {
      const deadline = Date.now() + (action.timeoutMs ?? 4000);
      let content = "";
      while (Date.now() < deadline) {
        if (fs.existsSync(file)) {
          content = fs.readFileSync(file, "utf8");
          if (action.equals === undefined ? content.trim().length > 0 : content.trim() === action.equals.trim()) return { ok: true, content };
        }
        await delay(15);
      }
      return { ok: false, content };
    }
    return {};
  },
  observe(_a: App) { return {}; },
  async close(a: App) { await cleanup(a); },
};

const ACTIONS: Act[] = [
  { op: "start", args: ["--watch=50", "run"] },
  { op: "waitIdle", cycle: 1 },
  { op: "write", path: "order-src", content: "o2" },
  { op: "waitIdle", cycle: 2 },
  { op: "waitFile", path: "ordered", equals: "o2", timeoutMs: 2000 },
  { op: "waitFile", path: "runs", equals: "x", timeoutMs: 2000 },
];

interface State { step: number; }

export default test<Act, State, { watch: typeof watch }>({
  id: "T020-02-runtime-watch-order-only",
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
    if (at === 4) assert(r.ok === true, "order-only-prerequisite-rebuilt", JSON.stringify(r));
    if (at === 5) {
      assert(
        r.ok === true,
        "order-only-change-does-not-rerun-cached-consumer",
        `cached consumer reran after order-only change: runs=${JSON.stringify(r.content)}`,
      );
    }
  },
});
