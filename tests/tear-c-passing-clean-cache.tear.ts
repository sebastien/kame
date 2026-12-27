import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./tear-kame-host";

const kame = kameHost({
  Kamefile:
    "default : ./build/out\n" +
    "./build/out : ./input\n" +
    "\t$ cp $inputs[0] $outputs[0]\n",
  input: "seed\n",
  "build/unrelated": "keep\n",
});

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "tear-c-passing-clean-cache",
  maxSteps: 7,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    const seq: KameAction[] = [
      { op: "run", args: ["default"] },
      { op: "run", args: ["do", "clean", "--dry-run", "--json"] },
      { op: "run", args: ["do", "clean", "--json"] },
      { op: "run", args: ["default"] },
      { op: "run", args: ["do", "cache", "clean", "--json"] },
      { op: "run", args: ["do", "clean", "--json"] },
    ];
    if (w.state.step < seq.length) return [choice<KameAction>(seq[w.state.step])];
    return [];
  },
  act(w, a) {
    w.state.step += 1;
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    const snap = w.snapshots.kame;
    assert(r.exit === 0, "command-succeeded", `exit ${r.exit}: ${r.stderr}`);
    if (w.state.step === 1) assert(snap.files["build/out"] === "seed\n", "built-output");
    if (w.state.step === 2) {
      const rep = JSON.parse(r.stdout) as { entries: { state: string }[]; removed: number };
      assert(rep.removed === 0 && rep.entries[0]?.state === "would-remove", "dry-run-preview", r.stdout);
      assert(snap.files["build/out"] === "seed\n", "dry-run-no-mutation");
    }
    if (w.state.step === 3) {
      const rep = JSON.parse(r.stdout) as { removed: number };
      assert(rep.removed === 1 && snap.files["build/out"] === undefined, "real-clean-removes-output", r.stdout);
      assert(snap.files.input === "seed\n" && snap.files["build/unrelated"] === "keep\n", "unrelated-and-input-preserved");
    }
    if (w.state.step === 6) {
      const rep = JSON.parse(r.stdout) as { removed: number };
      assert(rep.removed === 1 && snap.files["build/out"] === undefined, "cache-clean-preserves-ledger", r.stdout);
    }
  },
});
