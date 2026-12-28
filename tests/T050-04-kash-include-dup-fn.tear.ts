import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({
  "lib.kash": "f[a] = a\n",
  "inc.kash": "include ./lib.kash\ninclude ./lib.kash\nout![f[1]]\n",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T050-04-kash-include-dup-fn",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "run", "--allow-run", "--allow-read", "--allow-write", "--allow-env", "./inc.kash"],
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
      r.exit !== 0 && r.stderr.includes("DEF_INVALID"),
      "duplicate-included-function-rejected",
      `expected DEF_INVALID on repeated function include, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
