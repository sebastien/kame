import { assert, choice, host, test, type Choice } from "@anomaly/tear/mbt";
import { spawn, type ChildProcess } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const KAME = process.env.KAME_BIN ?? fileURLToPath(new URL("../dist/kame", import.meta.url));

interface Act {
  op: "run";
}

interface Reply {
  exit: number;
  childRecorded: boolean;
  childAlive: boolean;
  timedOut: boolean;
  error: string;
}

interface Snap {
  result: Reply | null;
}

interface App {
  dir: string;
  result: Reply | null;
}

const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

function startKame(dir: string, args: string[]): { child: ChildProcess; done: Promise<number> } {
  const child = spawn(KAME, args, {
    cwd: dir,
    env: process.env,
    detached: true,
    stdio: ["ignore", "ignore", "ignore"],
  });
  const done = new Promise<number>((resolve) => {
    child.once("error", () => resolve(1));
    child.once("close", (code) => resolve(code ?? 1));
  });
  return { child, done };
}

function waitExit(done: Promise<number>, ms: number): Promise<number | null> {
  return Promise.race([done, sleep(ms).then(() => null)]);
}

function killGroup(child: ChildProcess) {
  const pid = child.pid;
  if (!pid) return;
  try {
    process.kill(-pid, "SIGKILL");
  } catch {}
  try {
    process.kill(pid, "SIGKILL");
  } catch {}
}

function alive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

const probe = host<App, Act, Reply, Snap>({
  open: () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "kame-tear-svc-desc-"));
    fs.writeFileSync(
      path.join(dir, "Kamefile"),
      'service s : ; {shell = "sh", stop = {grace-ms = 100}}\n' +
        "\t(sleep 30 & echo $! > child.pid); exec sleep 30\n" +
        // Without a ready probe, a service is ready once its shell has started.
        'default : s ; {shell = "sh"}\n' +
        "\twhile [ ! -s child.pid ]; do sleep 0.02; done\n\ttouch done\n",
    );
    return { dir, result: null };
  },
  act: async (app) => {
    const proc = startKame(app.dir, ["--timeout", "5000", "default"]);
    const exit = await waitExit(proc.done, 8000);
    const timedOut = exit === null;
    if (timedOut) killGroup(proc.child);
    if (timedOut) await proc.done;
    const childFile = path.join(app.dir, "child.pid");
    let childRecorded = false;
    let childAlive = false;
    let childPid = 0;
    let error = "";
    if (fs.existsSync(childFile)) {
      const text = fs.readFileSync(childFile, "utf8").trim();
      childPid = Number(text);
      childRecorded = Number.isInteger(childPid) && childPid > 0;
      if (childRecorded) {
        // Give a correct teardown time to reap the adopted descendant.
        for (let i = 0; i < 10 && alive(childPid); i += 1) await sleep(50);
        childAlive = alive(childPid);
      }
    } else {
      error = "service background child did not record its pid";
    }
    if (childAlive) {
      try {
        process.kill(childPid, "SIGKILL");
      } catch {}
    }
    const result: Reply = {
      exit: exit ?? 124,
      childRecorded,
      childAlive,
      timedOut,
      error,
    };
    app.result = result;
    return result;
  },
  observe: (app) => ({ result: app.result }),
  close: (app) => {
    fs.rmSync(app.dir, { recursive: true, force: true });
  },
});

export default test<Act, undefined, { probe: typeof probe }>({
  id: "T024-05-runtime-service-descendant",
  maxSteps: 1,
  hosts: { probe },
  choices(): Choice<Act>[] {
    return [choice<Act>({ op: "run" })];
  },
  act(w, a) {
    w.hosts.probe.send(a);
  },
  reply(w, sent, reply) {
    const r = reply as Reply;
    assert(!r.timedOut && r.exit === 0, "service-build-succeeded", `exit ${r.exit}, timedOut ${r.timedOut}: ${r.error}`);
    assert(r.childRecorded, "service-child-recorded", r.error);
    assert(!r.childAlive, "service-teardown-reaps-descendants", "service teardown left its adopted descendant process alive");
  },
});
