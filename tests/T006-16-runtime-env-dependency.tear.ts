import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "./out : ; {shell = kash}\n" +
    "\twrite![./out env.MODE]\n" +
    "\t$ printf x >> runs\n",
});

const ACTIONS: KameAction[] = [
  { op: "run", args: ["--allow-env=MODE", "./out"], env: { MODE: "a" } },
  { op: "run", args: ["--allow-env=MODE", "./out"], env: { MODE: "a" } },
];

interface State {
  step: number;
}

export default test<KameAction, State, { kame: typeof kame }>({
  id: "T006-16-runtime-env-dependency",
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
    const snap = w.snapshots.kame;
    assert(r.exit === 0, "build-succeeded", `step ${at} exit ${r.exit}: ${r.stderr}`);
    if (at === 0) {
      assert(snap.files.out === "a", "first-build-output", JSON.stringify(snap.files.out));
      assert(snap.files.runs === "x", "first-recipe-ran", JSON.stringify(snap.files.runs));
      return;
    }
    // The named environment read is a material data dependency, so an
    // unchanged value makes this inputless file rule reusable.
    assert(
      snap.files.runs === "x" && snap.files.out === "a",
      "named-env-read-is-reusable",
      `runs=${JSON.stringify(snap.files.runs)} out=${JSON.stringify(snap.files.out)}`,
    );
  },
});
