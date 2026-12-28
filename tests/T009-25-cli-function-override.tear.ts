import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({ "fn.km": "f[x] = x\n" });

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T009-25-cli-function-override",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({ op: "run", args: ["do", "cat", "-f", "fn.km", "--define", "f=cli", "f"] }),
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
      r.exit === 1 && r.stderr.includes("DEF_INVALID"),
      "function-override-rejected",
      `expected DEF_INVALID for overriding declared function, got exit ${r.exit}: ${r.stderr.slice(0, 200)}`,
    );
  },
});
