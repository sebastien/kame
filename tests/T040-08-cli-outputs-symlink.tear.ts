import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "default : ./out\n" +
    "./out : ./input\n" +
    "\t$ cp $inputs[0] $outputs[0]\n",
  input: "seed\n",
});

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "T040-08-cli-outputs-symlink",
  maxSteps: 4,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    if (w.state.step === 0) return [choice<KameAction>({ op: "mkdir", path: ".kame/actual" })];
    if (w.state.step === 1) return [choice<KameAction>({ op: "symlink", path: ".kame/outputs", target: "actual" })];
    if (w.state.step === 2) return [choice<KameAction>({ op: "run", args: ["default"] })];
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
    if (w.state.step === 3) {
      assert(
        r.exit !== 0 || /symlink|outputs|ownership|warning/i.test(r.stderr),
        "outputs-symlink-not-followed",
        `ownership state was silently followed through a symlinked .kame/outputs (exit ${r.exit}, stderr ${r.stderr})`,
      );
    }
  },
});
