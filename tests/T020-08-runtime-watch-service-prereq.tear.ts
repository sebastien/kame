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
  initialStarts: number;
  finalStarts: number;
  preOut: string;
  idleCycles: number;
  completed: boolean;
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

function startKame(dir: string, args: string[]): { child: ChildProcess; done: Promise<number>; out: () => string } {
  const child = spawn(KAME, args, {
    cwd: dir,
    env: process.env,
    detached: true,
    stdio: ["ignore", "pipe", "pipe"],
  });
  let out = "";
  child.stdout?.setEncoding("utf8");
  child.stdout?.on("data", (chunk: string) => {
    out += chunk;
  });
  const done = new Promise<number>((resolve) => {
    child.once("error", () => resolve(1));
    child.once("close", (code) => resolve(code ?? 1));
  });
  return { child, done, out: () => out };
}

async function waitFor(check: () => boolean, ms: number): Promise<boolean> {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    if (check()) return true;
    await sleep(20);
  }
  return check();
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

const KAMEFILE =
  'pre : ./input ; {shell = "sh"}\n' +
  "\tcp ./input ./pre.out\n" +
  "\tprintf x >> pre-runs\n" +
  'service extra : pre ; {shell = "sh", stop = {grace-ms = 100}}\n' +
  "\tprintf x >> service.starts\n" +
  '\tprintf "%s\\n" "$$" > service.pid\n' +
  "\twhile :; do sleep 1; done\n" +
  'run-web : extra ; {shell = "sh"}\n' +
  "\tprintf x >> runs\n";

const probe = host<App, Act, Reply, Snap>({
  open: () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "kame-tear-watch-svc-"));
    fs.writeFileSync(path.join(dir, "input"), "one\n");
    fs.writeFileSync(path.join(dir, "Kamefile"), KAMEFILE);
    return { dir, result: null };
  },
  act: async (app) => {
    const proc = startKame(app.dir, ["--json", "--watch=200", "run-web"]);
    const read = (name: string) => {
      const file = path.join(app.dir, name);
      return fs.existsSync(file) ? fs.readFileSync(file, "utf8") : "";
    };
    let result: Reply = {
      initialStarts: 0,
      finalStarts: 0,
      preOut: "",
      idleCycles: 0,
      completed: false,
      error: "",
    };
    try {
      const initial = await waitFor(
        () =>
          read("service.starts").length > 0 &&
          read("runs").length > 0 &&
          read("service.pid").length > 0 &&
          proc.out().includes('"watch-idle"'),
        6000,
      );
      if (!initial) {
        result.error = "watch did not finish its initial cycle";
        return result;
      }
      const initialStarts = read("service.starts").length;
      fs.writeFileSync(path.join(app.dir, "input"), "two\n");
      fs.appendFileSync(path.join(app.dir, "Kamefile"), "# unrelated source edit\n");
      const rebuilt = await waitFor(
        () =>
          read("pre.out") === "two\n" &&
          (proc.out().match(/"type":"watch-idle"/g) ?? []).length >= 2,
        8000,
      );
      if (!rebuilt) {
        result = {
          ...result,
          initialStarts,
          preOut: read("pre.out"),
          idleCycles: (proc.out().match(/"type":"watch-idle"/g) ?? []).length,
          error: "watch did not rebuild prerequisite after source reload",
        };
        return result;
      }
      await sleep(300);
      result = {
        initialStarts,
        finalStarts: read("service.starts").length,
        preOut: read("pre.out"),
        idleCycles: (proc.out().match(/"type":"watch-idle"/g) ?? []).length,
        completed: true,
        error: "",
      };
      return result;
    } finally {
      try {
        if (proc.child.pid) process.kill(proc.child.pid, "SIGTERM");
      } catch {}
      const ended = await Promise.race([proc.done, sleep(3000).then(() => null)]);
      if (ended === null) killGroup(proc.child);
      await proc.done.catch(() => 1);
      const pidText = read("service.pid").trim();
      if (/^\d+$/.test(pidText)) {
        try {
          process.kill(Number(pidText), "SIGKILL");
        } catch {}
      }
      killGroup(proc.child);
      app.result = result;
    }
  },
  observe: (app) => ({ result: app.result }),
  close: (app) => {
    fs.rmSync(app.dir, { recursive: true, force: true });
  },
});

export default test<Act, undefined, { probe: typeof probe }>({
  id: "T020-08-runtime-watch-service-prereq",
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
    assert(r.completed, "watch-workflow-completed", r.error);
    assert(r.preOut === "two\n", "watch-rebuilt-prerequisite", `prerequisite output is ${JSON.stringify(r.preOut)}`);
    assert(
      r.finalStarts >= 2,
      "watch-reload-restarts-service-after-prereq-invalidation",
      `initial service starts ${r.initialStarts}, final ${r.finalStarts}; watch adopted the service despite invalidated prerequisite`,
    );
  },
});
