import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost(
  {
    Kamefile:
      "default : ./out\n" +
      "./out : ./input\n" +
      "\t$ cp $inputs[0] $outputs[0]\n" +
      "mutate :\n" +
      "\t$ ./mutate.sh\n",
    input: "seed\n",
    "mutate.sh":
      "#!/bin/sh\n" +
      "sed -i '$d' .kame/outputs/ledger\n" +
      "truncate -s -1 .kame/outputs/ledger\n",
  },
  { executable: ["mutate.sh"] },
);

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "T040-13-cli-clean-truncated-keep",
  maxSteps: 6,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    if (w.state.step === 0) return [choice<KameAction>({ op: "run", args: ["default"] })];
    if (w.state.step === 1) return [choice<KameAction>({ op: "run", args: ["do", "clean", "--keep", "./out"] })];
    if (w.state.step === 2) return [choice<KameAction>({ op: "run", args: ["mutate"] })];
    if (w.state.step === 3) return [choice<KameAction>({ op: "run", args: ["do", "clean", "--json"] })];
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
    if (w.state.step < 4) assert(r.exit === 0, "setup-succeeded", `exit ${r.exit}: ${r.stderr}`);
    if (w.state.step === 4) {
      const snap = w.snapshots.kame;
      assert(
        snap.files.out === "seed\n",
        "truncated-keep-record-protects-output",
        `clean removed kept output despite truncated keep marker: ${r.stdout}`,
      );
    }
  },
});
