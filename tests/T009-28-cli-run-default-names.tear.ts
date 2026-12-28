import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({ "values.km": "Y = 2\n" });

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T009-28-cli-run-default-names",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["do", "run", "-f", "values.km"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    assert(
      r.exit === 1 && r.stderr.includes("TGT_NO_DEFAULT") && r.stderr.includes("Y"),
      "run-default-lists-available-names",
      `expected TGT_NO_DEFAULT listing Y, got exit ${r.exit}: ${r.stderr.slice(0, 200)}`,
    );
  },
});
