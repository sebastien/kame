import { host } from "@anomaly/tear/mbt";
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

export const KAME =
  process.env.KAME_BIN ?? fileURLToPath(new URL("../../dist/kame", import.meta.url));

export type KameAction =
  | { op: "run"; args: string[]; env?: Record<string, string>; dir?: "project" | "parent"; withC?: boolean }
  | { op: "write"; path: string; content: string }
  | { op: "remove"; path: string }
  | { op: "mkdir"; path: string }
  | { op: "chmod"; path: string; mode: number }
  | { op: "symlink"; path: string; target: string }
  | { op: "hardlink"; path: string; target: string }
  | { op: "rename"; from: string; to: string }
  | { op: "touch"; path: string; mtime: number };

export interface KameReply {
  exit: number;
  stdout: string;
  stderr: string;
}

export interface KameSnap {
  files: Record<string, string>;
  symlinks: Record<string, string>;
  dirs: string[];
  exit: number | null;
  stdout: string;
  stderr: string;
}

interface App {
  dir: string;
  exit: number | null;
  stdout: string;
  stderr: string;
}

function stable(app: App, text: string): string {
  return text
    .split(app.dir)
    .join("<ROOT>")
    .replace(/\b\d+\.\d+s\b/g, "<duration>")
    .replace(/("(?:runtimeMS|elapsedMS)":)\d+/g, (_match, prefix) => prefix + "0");
}

function walk(app: App): Omit<KameSnap, "exit" | "stdout" | "stderr"> {
  const files: Record<string, string> = {};
  const symlinks: Record<string, string> = {};
  const dirs: string[] = [];
  const visit = (rel: string) => {
    const abs = path.join(app.dir, rel);
    for (const name of fs.readdirSync(abs).sort()) {
      const childRel = rel ? `${rel}/${name}` : name;
      if (childRel === ".kame") continue;
      const childAbs = path.join(app.dir, childRel);
      const st = fs.lstatSync(childAbs);
      if (st.isSymbolicLink()) symlinks[childRel] = fs.readlinkSync(childAbs);
      else if (st.isDirectory()) {
        dirs.push(childRel);
        visit(childRel);
      } else if (st.isFile()) files[childRel] = fs.readFileSync(childAbs, "utf8");
    }
  };
  visit("");
  return { files, symlinks, dirs };
}

export function kameHost(initial: Record<string, string>, options: { executable?: string[] } = {}) {
  return host<App, KameAction, KameReply, KameSnap>({
    open: () => {
      const dir = fs.mkdtempSync(path.join(os.tmpdir(), "kame-tear-"));
      for (const [rel, content] of Object.entries(initial)) {
        const abs = path.join(dir, rel);
        fs.mkdirSync(path.dirname(abs), { recursive: true });
        fs.writeFileSync(abs, content);
      }
      for (const rel of options.executable ?? []) fs.chmodSync(path.join(dir, rel), 0o755);
      return { dir, exit: null, stdout: "", stderr: "" };
    },
    act: (app, a) => {
      if (a.op === "run") {
        const argv = a.dir === "parent" && a.withC !== false ? ["-C", app.dir, ...a.args] : a.args;
        const r = spawnSync(KAME, argv, {
          cwd: a.dir === "parent" ? path.dirname(app.dir) : app.dir,
          env: { ...process.env, ...a.env },
          encoding: "utf8",
          timeout: 15000,
          maxBuffer: 8 * 1024 * 1024,
        });
        const exit = r.status ?? (r.error ? 1 : 0);
        app.exit = exit;
        app.stdout = stable(app, r.stdout ?? "");
        app.stderr = stable(app, r.stderr ?? (r.error ? String(r.error) : ""));
        return { exit, stdout: app.stdout, stderr: app.stderr };
      }
      const abs = path.join(app.dir, a.path);
      if (a.op === "write") {
        fs.mkdirSync(path.dirname(abs), { recursive: true });
        fs.writeFileSync(abs, a.content);
      } else if (a.op === "remove") {
        fs.rmSync(abs, { recursive: true, force: true });
      } else if (a.op === "mkdir") {
        fs.mkdirSync(abs, { recursive: true });
      } else if (a.op === "chmod") {
        fs.chmodSync(abs, a.mode);
      } else if (a.op === "symlink") {
        fs.mkdirSync(path.dirname(abs), { recursive: true });
        fs.symlinkSync(a.target, abs);
      } else if (a.op === "hardlink") {
        fs.linkSync(path.join(app.dir, a.target), abs);
      } else if (a.op === "rename") {
        fs.renameSync(path.join(app.dir, a.from), abs);
      } else if (a.op === "touch") {
        fs.utimesSync(abs, a.mtime, a.mtime);
      }
      return { exit: 0, stdout: "", stderr: "" };
    },
    observe: (app) => ({
      ...walk(app),
      exit: app.exit,
      stdout: app.stdout,
      stderr: app.stderr,
    }),
    close: (app) => {
      fs.rmSync(app.dir, { recursive: true, force: true });
    },
  });
}
