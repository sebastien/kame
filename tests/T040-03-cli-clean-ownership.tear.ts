import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "default : ./build/out\n" +
    "./build/out : ./input\n" +
    "\t$ cp $inputs[0] $outputs[0]\n",
  input: "seed\n",
  "build/unrelated": "keep\n",
});

interface State {
  kept: boolean;
  modified: boolean;
  owned: boolean;
  before: string | null;
  hadOutput: boolean;
}

function report(snap: { stdout: string }) {
  return JSON.parse(snap.stdout) as {
    entries: { path: string; state: string; reason: string }[];
    removed: number;
    preserved: number;
    missing: number;
    wouldRemove: number;
  };
}

export default test<KameAction, State, { kame: typeof kame }>({
  id: "T040-03-cli-clean-ownership",
  maxSteps: 14,
  hosts: { kame },
  state: () => ({ kept: false, modified: false, owned: false, before: null, hadOutput: false }),
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({ op: "run", args: ["default"] }, 2),
      choice<KameAction>({ op: "run", args: ["--force", "default"] }, 2),
      choice<KameAction>({ op: "write", path: "build/out", content: "edited\n" }),
      choice<KameAction>({ op: "remove", path: "build/out" }),
      choice<KameAction>({ op: "run", args: ["do", "clean", "--keep", "./build/out"] }),
      choice<KameAction>({ op: "run", args: ["do", "clean", "--release", "./build/out"] }),
      choice<KameAction>({ op: "run", args: ["do", "clean", "--json"] }, 2),
      choice<KameAction>({ op: "run", args: ["do", "clean", "--dry-run", "--json"] }),
    ];
  },
  act(w, a) {
    if (a.op === "run" && a.args[0] === "do" && a.args[1] === "clean" && a.args.includes("--json")) {
      w.state.before = JSON.stringify({
        files: w.snapshots.kame.files,
        symlinks: w.snapshots.kame.symlinks,
      });
    } else if (a.op === "run" && a.args.includes("default")) {
      w.state.hadOutput = w.snapshots.kame.files["build/out"] !== undefined;
    } else if (a.op === "write" || a.op === "remove") {
      if (a.path === "build/out") w.state.modified = true;
    }
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const snap = w.snapshots.kame;
    const r = reply as { exit: number; stdout: string };
    assert(r.exit === 0, "command-succeeded", `exit ${r.exit}: ${r.stderr}`);
    if (a.args.includes("default")) {
      const produced = a.args.includes("--force") || w.state.modified || !w.state.hadOutput;
      if (!w.state.owned && produced) w.state.owned = true;
      w.state.modified = false;
      assert(snap.files["build/out"] === "seed\n", "built-output-content", JSON.stringify(snap.files["build/out"]));
      return;
    }
    if (a.args[2] === "--keep") {
      w.state.kept = true;
      return;
    }
    if (a.args[2] === "--release") {
      w.state.owned = false;
      return;
    }
    if (a.args[2] === "--json" || a.args[2] === "--dry-run") {
      const dry = a.args.includes("--dry-run");
      const rep = report(snap);
      const entry = rep.entries.find((e) => e.path === "build/out");
      const out = snap.files["build/out"];
      const before = JSON.parse(w.state.before!);
      const beforeOut = before.files["build/out"] !== undefined;
      assert(snap.files.input === "seed\n", "input-preserved");
      assert(snap.files["build/unrelated"] === "keep\n", "unrelated-preserved");
      if (dry) {
        assert(
          JSON.stringify({ files: snap.files, symlinks: snap.symlinks }) === JSON.stringify({ files: before.files, symlinks: before.symlinks }),
          "dry-run-no-mutation",
        );
        assert(rep.removed === 0, "dry-run-removed-zero");
      }
      const expectedState = dry ? "would-remove" : "removed";
      if (!w.state.owned) {
        assert(rep.entries.length === 0 && rep.removed === 0, "unowned-not-listed", JSON.stringify(rep));
      } else if (w.state.kept || (w.state.modified && beforeOut)) {
        assert(rep.removed === 0, "preserved-not-removed", JSON.stringify(rep));
        assert(entry?.state === "preserved", "preserved-state", JSON.stringify(rep));
        if (w.state.kept) assert(entry?.reason === "explicitly-protected", "kept-reason", JSON.stringify(rep));
        else assert(entry?.reason === "artifact-changed", "modified-reason", JSON.stringify(rep));
      } else if (beforeOut) {
        assert(entry?.state === expectedState, "owned-eligible", JSON.stringify(rep));
      } else {
        assert(entry?.state === "missing", "owned-missing", JSON.stringify(rep));
      }
      if (!dry) {
        if (entry?.state === "removed") assert(out === undefined, "removed-absent", JSON.stringify(rep));
        if (entry?.state === "missing") assert(out === undefined, "missing-absent", JSON.stringify(rep));
        if (entry?.state === "preserved") assert(out !== undefined || w.state.kept, "preserved-present", JSON.stringify(rep));
        w.state.owned = entry?.state === "preserved";
      }
      if (entry?.state === "would-remove") assert(out !== undefined, "would-remove-present", JSON.stringify(rep));
    }
  },
});
