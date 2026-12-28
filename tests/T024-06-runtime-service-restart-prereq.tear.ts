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
  firstSeen: boolean;
  timedOut: boolean;
  result: string;
  preRuns: string;
  done: boolean;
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

async function waitFor(check: () => boolean, ms: number): Promise<boolean> {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (check()) return true;
    await sleep(15);
  }
  return check();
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

const probe = host<App, Act, Reply, Snap>({
  open: () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "kame-tear-svc-restart-"));
    fs.writeFileSync(path.join(dir, "input"), "one\n");
    fs.writeFileSync(
      path.join(dir, "svc.sh"),
      'echo "$$" >> service.pids\n' +
        "if [ ! -f first ]; then\n" +
        "  touch first\n" +
        "  sleep 0.3\n" +
        "  exit 1\n" +
        "fi\n" +
        "touch second\n" +
        "while :; do sleep 0.2; done\n",
    );
    fs.writeFileSync(
      path.join(dir, "Kamefile"),
      'pre : ./input ; {shell = "sh"}\n' +
        "\tcp ./input ./pre.out\n" +
        "\tprintf x >> pre-runs\n" +
        'service s : pre ; {shell = "sh", restart = {attempts = 1, backoff-ms = 100}, stop = {grace-ms = 100}}\n' +
        "\tsh svc.sh\n" +
        'default : s ; {shell = "sh"}\n' +
        "\twhile [ ! -f second ]; do sleep 0.05; done\n" +
        "\tcp ./pre.out ./result\n" +
        "\ttouch done\n",
    );
    return { dir, result: null };
  },
  act: async (app) => {
    const read = (name: string) => {
      const file = path.join(app.dir, name);
      return fs.existsSync(file) ? fs.readFileSync(file, "utf8") : "";
    };
    const proc = startKame(app.dir, ["--timeout", "5000", "default"]);
    let exit: number | null = null;
    let firstSeen = false;
    let error = "";
    try {
      firstSeen = await waitFor(() => fs.existsSync(path.join(app.dir, "first")) || proc.child.exitCode !== null, 5000);
      if (firstSeen) {
        fs.writeFileSync(path.join(app.dir, "input"), "two\n");
      } else {
        error = "service did not start its first attempt";
      }
      exit = await waitExit(proc.done, 8000);
      if (exit === null) {
        error = error || "build timed out";
        killGroup(proc.child);
        await proc.done;
      }
      const result: Reply = {
        exit: exit ?? 124,
        firstSeen,
        timedOut: exit === null,
        result: read("result"),
        preRuns: read("pre-runs"),
        done: fs.existsSync(path.join(app.dir, "done")),
        error,
      };
      app.result = result;
      return result;
    } finally {
      killGroup(proc.child);
      for (const line of read("service.pids").split(/\s+/)) {
        if (/^\d+$/.test(line)) {
          try {
            process.kill(Number(line), "SIGKILL");
          } catch {}
        }
      }
    }
  },
  observe: (app) => ({ result: app.result }),
  close: (app) => {
    fs.rmSync(app.dir, { recursive: true, force: true });
  },
});

export default test<Act, undefined, { probe: typeof probe }>({
  id: "T024-06-runtime-service-restart-prereq",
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
    assert(r.firstSeen && !r.timedOut && r.exit === 0, "service-restart-build-succeeded", `first=${r.firstSeen} timedOut=${r.timedOut} exit=${r.exit}: ${r.error}`);
    assert(
      r.result === "two\n" && r.preRuns === "xx",
      "service-restart-rebuilds-invalidated-prerequisite",
      `service restart used stale prerequisite: result=${JSON.stringify(r.result)} pre-runs=${JSON.stringify(r.preRuns)}`,
    );
  },
});
