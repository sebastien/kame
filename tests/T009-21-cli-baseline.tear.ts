import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  "Makefile.km":
    "default : ./out\n" +
    "./out : ./in\n" +
    "\t$ cp $inputs[0] $outputs[0]\n",
  "in": "seed\n",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T009-21-cli-baseline",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({ op: "run", args: ["do", "list", "--json"] }),
      choice<KameAction>({ op: "run", args: ["do", "fmt", "--lang", "expr", "-c", "[1,  2]"] }),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    if (a.args.includes("list")) {
      assert(
        r.exit === 0 && r.stdout === '["./out","default"]\n',
        "baseline-list-json",
        `list mismatch: exit ${r.exit} stdout ${JSON.stringify(r.stdout)}`,
      );
    } else {
      assert(
        r.exit === 0 && r.stdout === "[1, 2]\n",
        "baseline-fmt-expression",
        `fmt mismatch: exit ${r.exit} stdout ${JSON.stringify(r.stdout)}`,
      );
    }
  },
});
