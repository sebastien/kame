import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "default : ./build/out\n" +
    "./build/out : ./input\n" +
    "\t$ cp $inputs[0] $outputs[0]\n",
  input: "seed\n",
});

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "T040-07-cli-clean-human-provenance",
  maxSteps: 3,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    if (w.state.step === 0) return [choice<KameAction>({ op: "run", args: ["default"] })];
    if (w.state.step === 1) return [choice<KameAction>({ op: "run", args: ["do", "clean"] })];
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
    if (w.state.step === 2) {
      assert(
        r.exit === 0 && (r.stderr.includes("./build/out") || /producer|provenance/i.test(r.stderr)),
        "human-report-includes-provenance",
        `human clean report omitted producer provenance: ${r.stderr}`,
      );
    }
  },
});
