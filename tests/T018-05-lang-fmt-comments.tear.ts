import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({ "a.km": "value = 1 # trailing\n" });

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T018-05-lang-fmt-comments",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["do", "fmt", "a.km"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    assert(
      r.exit === 0 && r.stdout.includes("# trailing"),
      "fmt-preserves-trailing-comment",
      `expected trailing comment preserved, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)}`,
    );
  },
});
