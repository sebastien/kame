import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});
const source = 'x = import["./lib"]\n';

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T050-03-kash-import-operand",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "parse", "--lang", "kash", "--json", "-c", source],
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
      "parse-rejects-quoted-import-operand",
      `expected PARSE_ERR for quoted import operand, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
