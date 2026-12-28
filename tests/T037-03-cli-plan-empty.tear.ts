import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({ "empty.km": "" });

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T037-03-cli-plan-empty",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["do", "plan", "-f", "empty.km"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    assert(
      r.exit === 1 && r.stderr.includes("TGT_NO_DEFAULT"),
      "plan-empty-reports-no-default",
      `expected TGT_NO_DEFAULT, got exit ${r.exit} stdout ${JSON.stringify(r.stdout.slice(0, 120))} stderr ${JSON.stringify(r.stderr.slice(0, 120))}`,
    );
  },
});
