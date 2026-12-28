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
  pgidPresent: boolean;
  separate: boolean;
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

const probe = host<App, Act, Reply, Snap>({
  open: () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "kame-tear-pgid-"));
    fs.writeFileSync(path.join(dir, "in"), "seed\n");
    fs.writeFileSync(path.join(dir, "pg.sh"), '#!/bin/sh\nprintf "%s %s\\n" "$$" "$(ps -o pgid= -p $$ | tr -d " ")" > pg.out\ncp "$1" "$2"\n');
    fs.writeFileSync(
      path.join(dir, "Kamefile"),
      "default : ./out\n./out : ./in\n\t$ sh pg.sh $inputs[0] $outputs[0]\n",
    );
    return { dir, result: null };
  },
  act: async (app) => {
    const proc = startKame(app.dir, ["default"]);
    let exit = await waitExit(proc.done, 5000);
    if (exit === null) {
      killGroup(proc.child);
      await proc.done;
      exit = 124;
    }
    const pgFile = path.join(app.dir, "pg.out");
    let pgidPresent = false;
    let separate = false;
    let error = "";
    if (fs.existsSync(pgFile)) {
      const [childPid, childPgid] = fs.readFileSync(pgFile, "utf8").trim().split(/\s+/);
      pgidPresent = Boolean(childPid && childPgid);
      separate = pgidPresent && childPgid !== String(proc.child.pid);
      if (!separate) {
        error = childPgid === String(proc.child.pid)
          ? "recipe child remained in the Kame process group"
          : "recipe child has no distinct process group";
      }
    } else {
      error = "recipe script did not record its process group";
    }
    const result: Reply = { exit, pgidPresent, separate, error };
    app.result = result;
    return result;
  },
  observe: (app) => ({ result: app.result }),
  close: (app) => {
    fs.rmSync(app.dir, { recursive: true, force: true });
  },
});

export default test<Act, undefined, { probe: typeof probe }>({
  id: "T003-04-host-child-pgid",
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
    assert(r.exit === 0, "recipe-build-succeeded", `exit ${r.exit}: ${r.error}`);
    assert(r.pgidPresent, "recipe-child-recorded-pgid", r.error);
    assert(r.separate, "recipe-child-new-process-group", r.error);
  },
});
