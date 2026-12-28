import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "default : ./out\n" +
    "./out : ./input\n" +
    '\t$ test "$(pwd)" = "$(printenv PWD)"\n' +
    "\t$ cp $inputs[0] $outputs[0]\n",
  input: "seed\n",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T003-03-host-recipe-cwd",
  maxSteps: 3,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["default"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stderr: string };
    assert(r.exit === 0, "recipe-pwd-matches", `exit ${r.exit}: ${r.stderr}`);
  },
});
