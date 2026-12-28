import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({ "defs.km": 'MODE ?= "authored"\n' });

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T009-27-cli-repeated-set",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "cat", "-f", "defs.km", "--set", 'MODE="one"', "--set", 'MODE="two"', "MODE"],
      }),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    assert(
      r.exit === 0 && r.stdout === "two",
      "repeated-set-last-wins",
      `expected last --set value 'two', got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr.slice(0, 200))}`,
    );
  },
});
