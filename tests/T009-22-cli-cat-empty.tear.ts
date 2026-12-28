import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({ "empty.km": "" });

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T009-22-cli-cat-empty",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["do", "cat", "-f", "empty.km"] })];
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
      "cat-empty-reports-no-default",
      `expected TGT_NO_DEFAULT, got exit ${r.exit}: ${r.stderr.slice(0, 200)}`,
    );
  },
});
