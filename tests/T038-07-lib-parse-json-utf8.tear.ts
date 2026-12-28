import { assert, choice, host, test, type Choice } from "@anomaly/tear/mbt";
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const KAME =
  process.env.KAME_BIN ?? fileURLToPath(new URL("../dist/kame", import.meta.url));

type Act = { op: "run"; args: string[] };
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

const kame = host<App, Act, Reply, Snap>({
  open: () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "kame-r-json-utf8-"));
    fs.writeFileSync(path.join(dir, "bad.json"), Buffer.from([0x7b, 0x22, 0x73, 0x22, 0x3a, 0x22, 0xff, 0x22, 0x7d]));
    return { dir, exit: null, stdout: "", stderr: "" };
  },
  act: (app, a) => {
    const args = a.args.map((s) => s.split("<ROOT>").join(app.dir));
    const r = spawnSync(KAME, args, {
      cwd: app.dir,
      encoding: "utf8",
      timeout: 15000,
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

export default test<Act, undefined, { kame: typeof kame }>({
  id: "T038-07-lib-parse-json-utf8",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<Act>[] {
    return [
      choice<Act>({
        op: "run",
        args: [
          "do",
          "run",
          "--lang",
          "expr",
          "--allow-read=<ROOT>",
          "-c",
          "parse-json[read[./bad.json]]",
        ],
      }),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const r = reply as Reply;
    assert(
      r.exit === 1 && r.stderr.includes("JSON_INVALID") && r.stdout === "",
      "parse-json-rejects-invalid-utf8-bytes",
      `expected JSON_INVALID, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr.slice(0, 200))}`,
    );
  },
});
