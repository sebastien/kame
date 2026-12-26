// node --test wasm/claims.test.mjs
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn } from "node:child_process";
import { Claims } from "./claims.mjs";

const module = new URL("./claims.mjs", import.meta.url).href;
const start = (code, ...args) => spawn(process.execPath, ["--input-type=module", "-e", `import fs from "node:fs"; import { Claims } from ${JSON.stringify(module)}; const c = new Claims(), args = process.argv.slice(1); ${code}`, ...args], { stdio: ["ignore", "pipe", "inherit"] });
const ended = (p) => new Promise((resolve) => p.on("exit", resolve));

function place(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "kame-claims-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  return path.join(dir, "lock");
}

test("one process at a time changes a file, though some are killed", { timeout: 60000 }, async (t) => {
  const file = place(t);
  fs.writeFileSync(`${file}.count`, "0");
  const work = `
    const [file, times] = args;
    const wait = () => new Promise((r) => setTimeout(r, Math.random() * 3));
    for (let k = 0; k < Number(times); k++) {
      while (!c.take(file, false)) await wait();
      const n = Number(fs.readFileSync(file + ".count", "utf8"));
      if (k % 5 === 0) await wait();
      fs.writeFileSync(file + ".next", String(n + 1));
      fs.renameSync(file + ".next", file + ".count");
      c.drop(file);
    }`;
  const killed = Array.from({ length: 3 }, () => start(`while (!c.take(args[0], false)) await new Promise((r) => setTimeout(r, 2)); console.log("held"); setInterval(() => {}, 1000);`, file));
  for (const p of killed) p.stdout.once("data", () => p.kill("SIGKILL"));
  const gone = Promise.all(killed.map(ended));
  const codes = await Promise.all(Array.from({ length: 6 }, () => ended(start(work, file, "150"))));
  await gone;
  assert.deepEqual(codes, [0, 0, 0, 0, 0, 0]);
  assert.equal(fs.readFileSync(`${file}.count`, "utf8"), "900");
});

test("shared claims go together and keep others out", async (t) => {
  const file = place(t);
  const own = new Claims();
  const other = start(`console.log(c.take(args[0], true)); process.on("SIGTERM", () => {}); setInterval(() => {}, 1000);`, file);
  assert.equal(String(await new Promise((r) => other.stdout.once("data", r))), "true\n");
  assert.equal(own.take(file, true), true);
  assert.equal(own.take(file, false), false);
  const gone = ended(other);
  other.kill("SIGKILL");
  await gone;
  assert.equal(own.take(file, false), true);
  own.drop(file);
  assert.equal(fs.existsSync(`${file}.held`), false);
});

const flock = process.platform === "linux" && fs.existsSync("/usr/bin/flock");
test("a lock of the kernel keeps claims out", { skip: !flock }, async (t) => {
  const file = place(t);
  const fd = fs.openSync(file, "w+");
  t.after(() => fs.closeSync(fd));
  const own = new Claims();
  for (const [how, shared, exclusive] of [["-x", false, false], ["-s", true, false]]) {
    const other = spawn("/usr/bin/flock", [how, "-o", file, "sh", "-c", "echo held; exec sleep 30"], { stdio: ["ignore", "pipe", "inherit"] });
    await new Promise((r) => other.stdout.once("data", r));
    assert.equal(own.take(file, true, fd), shared, `shared beside ${how}`);
    own.drop(file);
    assert.equal(own.take(file, false, fd), exclusive, `alone beside ${how}`);
    assert.equal(own.ownerOf(file, fd), other.pid);
    const gone = ended(other);
    process.kill(Number(fs.readFileSync(`/proc/${other.pid}/task/${other.pid}/children`, "latin1").trim()), "SIGTERM");
    await gone;
    assert.equal(own.take(file, false, fd), true);
    own.drop(file);
    assert.equal(fs.existsSync(`${file}.held`), false);
  }
});
