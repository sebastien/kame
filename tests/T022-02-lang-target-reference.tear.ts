import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    'deploy[environment region?="us-east"] :\n' +
    "\t$ printf '%s %s' $environment $region >> log\n" +
    'production = deploy["production"]\n',
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T022-02-lang-target-reference",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["production"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    if (sent.action.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    const log = w.snapshots.kame.files.log;
    // Requesting a definition whose value is a target reference builds it.
    assert(
      r.exit === 0 && log === "production us-east",
      "definition-target-ref-built",
      `exit=${r.exit} log=${JSON.stringify(log)} stderr=${r.stderr}`,
    );
  },
});
