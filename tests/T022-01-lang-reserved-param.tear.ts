import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile: "pick[captures] :\n\t$ printf '%s' $captures > result\n",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T022-01-lang-reserved-param",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["pick", "captures=ARG"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    if (sent.action.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    const result = w.snapshots.kame.files.result;
    assert(
      r.exit !== 0 && result === undefined,
      "reserved-target-parameter-rejected",
      `exit=${r.exit} result=${JSON.stringify(result)} stderr=${r.stderr}`,
    );
  },
});
