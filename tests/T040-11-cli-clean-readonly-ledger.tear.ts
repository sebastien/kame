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
  id: "T040-11-cli-clean-readonly-ledger",
  maxSteps: 5,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    if (w.state.step === 0) return [choice<KameAction>({ op: "run", args: ["default"] })];
    if (w.state.step === 1) return [choice<KameAction>({ op: "chmod", path: ".kame/outputs/ledger", mode: 0o444 })];
    if (w.state.step === 2) return [choice<KameAction>({ op: "write", path: "input", content: "changed\n" })];
    if (w.state.step === 3) return [choice<KameAction>({ op: "run", args: ["default"] })];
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
    if (w.state.step === 4) {
      assert(
        r.exit !== 0 || /ownership|ledger|CLEAN_STATE|record|warning/i.test(r.stderr),
        "recording-failure-visible",
        `unrecordable production reported success without diagnostic: ${r.stderr}`,
      );
    }
  },
});
