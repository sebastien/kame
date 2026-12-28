import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});
const source = "t[x x] :\n\t$ true\n";

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T022-04-lang-target-param-validation",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "parse", "--lang", "km", "--json", "-c", source],
      }),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as KameReply;
    const output = r.stdout + r.stderr;
    assert(
      r.exit !== 0 && output.includes("PARSE_ERR"),
      "parse-rejects-duplicate-target-parameter",
      `expected PARSE_ERR for duplicate target parameter, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
