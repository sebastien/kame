import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile: "cached memo :\n\t$ printf x >> runs\n",
});

const ACTIONS: KameAction[] = [
  { op: "run", args: ["memo"] },
  { op: "run", args: ["do", "cache", "clean", "--json"] },
  { op: "run", args: ["do", "run", "--lang", "expr", "--allow-read", "-c", "exists?[./.kame/cache/timing/times]"] },
];

interface State {
  step: number;
}

export default test<KameAction, State, { kame: typeof kame }>({
  id: "T008-04-cache-clean-timing",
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
    const at = w.state.step;
    w.state.step += 1;
    assert(r.exit === 0, "command-succeeded", `step ${at} exit ${r.exit}: ${r.stderr}`);
    if (at === 0) {
      assert(w.snapshots.kame.files.runs === "x", "cached-task-ran", JSON.stringify(w.snapshots.kame.files.runs));
      return;
    }
    if (at === 1) return;
    // Cache clean removes timing history as well as task records.
    assert(
      r.stdout.trim() === "false",
      "cache-clean-removes-timing",
      `timing history still present: ${r.stdout.trim()}`,
    );
  },
});
