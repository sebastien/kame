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
    dir: fs.mkdtempSync(path.join(os.tmpdir(), "kame-r-py-target-")),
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

const script = `import asyncio, json, os
from kame import Kame

async def main():
    async with Kame(os.environ["KAME_R_CLI"], cwd=".") as kame:
        program = await kame.compile('answer = 42\\n./out : = "v"\\n', name='t.km')
        built = await program.build("out", grants={'write': ['.'], 'read': ['.']})
        print(json.dumps([built["results"], os.path.exists("out")]))

asyncio.run(main())
`;

export default test<Act, undefined, { py: typeof py }>({
  id: "T028-01-cli-python-build-target",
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
    if (r.exit !== 0) {
      assert(
        false,
        "python-build-matches-normalized-target-value",
        `python failed exit ${r.exit} stderr ${JSON.stringify(r.stderr.slice(0, 200))}`,
      );
    }
    const [results, exists] = JSON.parse(r.stdout) as [
      { target: string; value: unknown }[],
      boolean,
    ];
    assert(
      exists === true && results[0]?.target === "out" && results[0]?.value != null,
      "python-build-matches-normalized-target-value",
      `expected non-null value for built target out, got ${JSON.stringify(results)} (file exists: ${exists})`,
    );
  },
});
