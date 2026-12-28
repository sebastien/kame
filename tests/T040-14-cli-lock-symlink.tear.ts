import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const IMPORTANT = "KEEP THIS IMPORTANT FILE\n";
const kame = kameHost({
  Kamefile:
    "default : ./out\n" +
    "./out : ./in\n" +
    "\t$ cp $inputs[0] $outputs[0]\n",
  in: "seed\n",
  important: IMPORTANT,
});

const ACTIONS: KameAction[] = [
  { op: "mkdir", path: ".kame/outputs" },
  { op: "symlink", path: ".kame/outputs/lock", target: "../../important" },
  { op: "run", args: ["default"] },
];

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "T040-14-cli-lock-symlink",
  maxSteps: ACTIONS.length,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    const next = ACTIONS[w.state.step];
    return next ? [choice<KameAction>(next)] : [];
  },
  act(w, a) {
    w.state.step += 1;
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stderr: string };
    const snap = w.snapshots.kame;
    assert(
      snap.files.important === IMPORTANT,
      "lock-symlink-does-not-destroy-target",
      `project lock symlink was followed; important file is ${JSON.stringify(snap.files.important)} after exit ${r.exit}: ${r.stderr}`,
    );
  },
});
