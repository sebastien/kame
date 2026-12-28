import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  "group.km":
    "./out/{n}.a ./out/{n}.b :\n" +
    "\t$ printf group-a > $outputs[0]\n" +
    "\t$ printf group-b > $outputs[1]\n" +
    "./out/special.b :\n" +
    "\t$ printf special-b > $outputs[0]\n",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T045-02-patterns-group-shadow-plan",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({ op: "run", args: ["do", "plan", "--json", "-f", "group.km", "./out/special.a"] }),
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
      r.exit === 1 && (r.stdout + r.stderr).includes("TGT_AMBIG"),
      "shadowed-group-rejected",
      `expected TGT_AMBIG for grouped sibling shadowed by literal, got exit ${r.exit}: ${(r.stdout + r.stderr).slice(0, 300)}`,
    );
  },
});
