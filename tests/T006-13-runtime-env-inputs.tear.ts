import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    'SHELL = "sh"\n' +
    'ENV_INPUTS = ["A"]\n' +
    "default : ./out\n" +
    "./out : ./input\n" +
    "\tprintenv A B > @{outputs[0]}\n",
  input: "seed\n",
});

function build(env: Record<string, string>): KameAction {
  return { op: "run", args: ["default"], env };
}

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T006-13-runtime-env-inputs",
  maxSteps: 6,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>(build({ A: "a1", B: "b1", KAME_ENV_INPUTS: "B" }), 2),
      choice<KameAction>(build({ A: "a2", B: "b1", KAME_ENV_INPUTS: "B" }), 2),
      choice<KameAction>(build({ A: "a1", B: "b2", KAME_ENV_INPUTS: "B" }), 2),
      choice<KameAction>(build({ A: "a2", B: "b2", KAME_ENV_INPUTS: "B" }), 2),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stderr: string };
    assert(r.exit === 0, "build-succeeded", `exit ${r.exit}: ${r.stderr}`);
    const out = w.snapshots.kame.files.out;
    const want = `${a.env!.A}\n${a.env!.B}\n`;
    assert(out === want, "monitored-env-reflected", `expected ${JSON.stringify(want)}, got ${JSON.stringify(out)}`);
  },
});
