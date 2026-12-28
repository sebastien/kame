import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});
const source = "out[a ?=  1 +  2] :\n\t$ true\n";

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T018-04-lang-fmt-rule-signature",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "fmt", "--lang", "km", "-c", source],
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
    assert(
      r.exit === 0 && r.stdout === "out[a?=1 + 2] :\n\t$ true\n",
      "fmt-canonicalizes-target-signature",
      `expected canonical target signature, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
