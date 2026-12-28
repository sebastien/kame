import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile: "cached memo :\n\t$ printf x >> runs\n",
});

const ACTIONS: KameAction[] = [
  { op: "run", args: ["--timeout", "5000", "memo"] },
  { op: "run", args: ["--timeout", "6000", "memo"] },
];

interface State {
  step: number;
}

export default test<KameAction, State, { kame: typeof kame }>({
  id: "T008-05-cache-timeout-identity",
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
    const runs = w.snapshots.kame.files.runs;
    assert(r.exit === 0, "command-succeeded", `step ${at} exit ${r.exit}: ${r.stderr}`);
    if (at === 0) {
      assert(runs === "x", "first-cached-task-ran", JSON.stringify(runs));
      return;
    }
    // An explicit timeout setting is part of cached-task identity.
    assert(runs === "xx", "timeout-change-invalidates-cache", `runs=${JSON.stringify(runs)}`);
  },
});
