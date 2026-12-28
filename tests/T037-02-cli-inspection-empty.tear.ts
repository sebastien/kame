import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({ "empty.km": "" });

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T037-02-cli-inspection-empty",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({ op: "run", args: ["do", "inputs", "-f", "empty.km"] }),
      choice<KameAction>({ op: "run", args: ["do", "outputs", "-f", "empty.km"] }),
      choice<KameAction>({ op: "run", args: ["do", "span", "-f", "empty.km"] }),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    const command = a.args[1];
    assert(
      r.exit === 1 && r.stderr.includes("TGT_NO_DEFAULT"),
      "inspection-empty-reports-no-default",
      `${command} with empty source expected TGT_NO_DEFAULT, got exit ${r.exit}: ${r.stderr.slice(0, 200)}`,
    );
  },
});
