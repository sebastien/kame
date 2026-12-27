import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./tear-kame-host";

const kame = kameHost({ "Makefile.km": "default :\n\t$ echo base\n" });

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "tear-i-c-order-discovery",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["-c", 'out!["frag"]', "default"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    assert(
      r.exit === 0 && r.stdout.includes("base") && r.stdout.includes("frag"),
      "c-before-target-discovers-build",
      `expected discovered default plus inline fragment, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr.slice(0, 200))}`,
    );
  },
});
