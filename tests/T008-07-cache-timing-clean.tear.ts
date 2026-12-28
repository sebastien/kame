import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost(
  {
    Kamefile:
      "default : ./out\n" +
      "./out : ./input\n" +
      "\t$ cp $inputs[0] $outputs[0]\n" +
      "timing-probe :\n" +
      "\t$ ./probe.sh\n",
    input: "seed\n",
    "probe.sh": "#!/bin/sh\nif test -e .kame/cache/timing/times; then printf yes > timing-survived; fi\n",
  },
  { executable: ["probe.sh"] },
);

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "T008-07-cache-timing-clean",
  maxSteps: 4,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    if (w.state.step === 0) return [choice<KameAction>({ op: "run", args: ["default"] })];
    if (w.state.step === 1) return [choice<KameAction>({ op: "run", args: ["do", "cache", "clean", "--json"] })];
    if (w.state.step === 2) return [choice<KameAction>({ op: "run", args: ["timing-probe"] })];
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
    if (w.state.step === 1) assert(r.exit === 0, "build-succeeded", `exit ${r.exit}: ${r.stderr}`);
    if (w.state.step === 2) assert(r.exit === 0, "cache-clean-succeeded", `exit ${r.exit}: ${r.stderr}`);
    if (w.state.step === 3) {
      assert(r.exit === 0, "probe-succeeded", `exit ${r.exit}: ${r.stderr}`);
      const snap = w.snapshots.kame;
      assert(
        snap.files["timing-survived"] === undefined,
        "cache-clean-removes-timing",
        "timing history survived cache clean",
      );
    }
  },
});
