import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    'SHELL = "sh"\n' +
    'ENV_INPUTS = ["-B"]\n' +
    "default : ./out\n" +
    "./out : ./input\n" +
    "\tprintenv B > @{outputs[0]}\n",
  input: "seed\n",
});

const ACTIONS: KameAction[] = [
  { op: "run", args: ["default"], env: { B: "one", KAME_ENV_INPUTS: "B" } },
  { op: "run", args: ["default"], env: { B: "two", KAME_ENV_INPUTS: "B" } },
];

interface State {
  step: number;
}

export default test<KameAction, State, { kame: typeof kame }>({
  id: "T006-17-runtime-env-inputs-order",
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
    const a = sent.action;
    if (a.op !== "run") {
      w.state.step += 1;
      return;
    }
    const r = reply as { exit: number; stdout: string; stderr: string };
    const snap = w.snapshots.kame;
    const at = w.state.step;
    w.state.step += 1;
    assert(r.exit === 0, "build-succeeded", `exit ${r.exit}: ${r.stderr}`);
    if (at === 0) {
      assert(snap.files.out === "one\n", "first-build-output", JSON.stringify(snap.files.out));
      return;
    }
    // KAME_ENV_INPUTS entries precede Kamefile entries; the last matching
    // entry is -B, so B is not monitored and the file stays fresh.
    assert(
      snap.files.out === "one\n",
      "kame-env-inputs-precedes-env-inputs",
      `expected fresh output "one\\n", got ${JSON.stringify(snap.files.out)}`,
    );
  },
});
