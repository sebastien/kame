import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "default : ./.kame/out\n" +
    "./.kame/out : ./input\n" +
    "\t$ cp ./input ./.kame/out\n" +
    "\t$ chmod 000 ./.kame/out\n",
  input: "seed\n",
});

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "T039-01-runtime-unreadable-output",
  maxSteps: 2,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    if (w.state.step === 0) return [choice<KameAction>({ op: "run", args: ["default"] })];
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
    assert(
      r.exit !== 0,
      "unreadable-declared-output-rejected",
      `build accepted unreadable declared output: exit ${r.exit} ${r.stderr}`,
    );
  },
});
