import { assert, choice, host, test, type Choice } from "@anomaly/tear/mbt";
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const KAME =
  process.env.KAME_BIN ?? fileURLToPath(new URL("../dist/kame", import.meta.url));
const PYPATH = fileURLToPath(new URL("../src/py", import.meta.url));

type Act = { op: "python"; script: string };
interface Reply {
  exit: number;
  stdout: string;
  stderr: string;
}
interface App {
  dir: string;
  exit: number | null;
  stdout: string;
  stderr: string;
}
interface Snap {
  exit: number | null;
  stdout: string;
  stderr: string;
}

const py = host<App, Act, Reply, Snap>({
  open: () => ({
    dir: fs.mkdtempSync(path.join(os.tmpdir(), "kame-r-py-error-")),
    exit: null,
    stdout: "",
    stderr: "",
  }),
  act: (app, a) => {
    const r = spawnSync("python3", ["-c", a.script], {
      cwd: app.dir,
      encoding: "utf8",
      timeout: 20000,
      env: { ...process.env, PYTHONPATH: PYPATH, KAME_R_CLI: KAME },
    });
    const clean = (s: string | null | undefined) =>
      (s ?? "").split(app.dir).join("<ROOT>");
    app.exit = r.status ?? (r.error ? 1 : 0);
    app.stdout = clean(r.stdout);
    app.stderr = clean(r.stderr || (r.error ? String(r.error) : ""));
    return { exit: app.exit, stdout: app.stdout, stderr: app.stderr };
  },
  observe: (app) => ({
    exit: app.exit,
    stdout: app.stdout,
    stderr: app.stderr,
  }),
  close: (app) => fs.rmSync(app.dir, { recursive: true, force: true }),
});

const script = `import asyncio, os
from kame import Kame, KameError

async def main():
    cases = [
        (os.environ.get("NO_SUCH_KAME", "/nonexistent-kame-r"), "."),
        (os.environ["KAME_R_CLI"], "missing-dir-r"),
    ]
    for executable, cwd in cases:
        client = Kame(executable, cwd=cwd)
        try:
            await client.evaluate("1")
            print("ok")
        except Exception as error:
            print(type(error).__name__, isinstance(error, KameError), hasattr(error, "returncode"), hasattr(error, "stderr"))
        finally:
            await client.close()

asyncio.run(main())
`;

export default test<Act, undefined, { py: typeof py }>({
  id: "T028-02-cli-python-error",
  maxSteps: 1,
  hosts: { py },
  choices(): Choice<Act>[] {
    return [choice<Act>({ op: "python", script })];
  },
  act(w, a) {
    w.hosts.py.send(a);
  },
  reply(w, sent, reply) {
    const r = reply as Reply;
    const lines = r.stdout.trim().split("\n");
    const ok =
      r.exit === 0 &&
      lines.length === 2 &&
      lines.every((line) => line === "KameError True True True");
    assert(
      ok,
      "python-spawn-failures-raise-kameerror",
      `expected two KameError failures, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr.slice(0, 200))}`,
    );
  },
});
