import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "./out/{name}.js ./out/{name}.map : ./src/{name}.js\n" +
    "\t$ cp $inputs[0] $outputs[0]\n" +
    "\t$ printf x >> broad.log\n" +
    "\t$ touch $outputs[1]\n" +
    "./out/special.js :\n" +
    "\t$ printf literal > $outputs[0]\n",
  "src/special.js": "source\n",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T045-01-patterns-group-shadow",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["./out/special.map"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    if (sent.action.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    const snap = w.snapshots.kame;
    // The group renders sibling ./out/special.js, which is owned by the
    // literal rule. Planning must reject the shadowed group before execution.
    assert(
      r.exit !== 0 && r.stderr.includes("TGT_AMBIG") && snap.files["broad.log"] === undefined,
      "shadowed-sibling-rejected",
      `exit=${r.exit} broad=${JSON.stringify(snap.files["broad.log"])} stderr=${r.stderr}`,
    );
  },
});
