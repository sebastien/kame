import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "./out : ./in ; {shell = kash}\n" +
    "\tx := $(printf abc)\n" +
    "\twrite![./out x]\n",
  in: "seed\n",
});

const ACTIONS: KameAction[] = [
  { op: "run", args: ["--allow-run", "--capture-limit", "10", "./out"] },
  { op: "run", args: ["--allow-run", "--capture-limit", "2", "./out"] },
];

interface State {
  step: number;
}

export default test<KameAction, State, { kame: typeof kame }>({
  id: "T008-06-cache-capture-limit",
  maxSteps: ACTIONS.length,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    const next = ACTIONS[w.state.step];
    return next ? [choice<KameAction>(next)] : [];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    if (sent.action.op !== "run") {
      w.state.step += 1;
      return;
    }
    const r = reply as { exit: number; stdout: string; stderr: string };
    const at = w.state.step;
    w.state.step += 1;
    if (at === 0) {
      assert(r.exit === 0, "first-build-succeeded", `exit ${r.exit}: ${r.stderr}`);
      assert(w.snapshots.kame.files.out === "abc", "first-build-output", JSON.stringify(w.snapshots.kame.files.out));
      return;
    }
    // Lowering the capture limit changes execution behavior and must
    // invalidate reuse; recomputation fails with CAPTURE_LIMIT.
    assert(
      r.exit !== 0 && r.stderr.includes("CAPTURE_LIMIT"),
      "capture-limit-change-invalidates",
      `exit=${r.exit} out=${JSON.stringify(w.snapshots.kame.files.out)} stderr=${r.stderr}`,
    );
  },
});
