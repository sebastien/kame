import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});
const source = "f[x] =\n\tunknown\ng[] =\n \tf[1]\ng[]\n";

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T011-05-diag-trace-tab-column",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "run", "--lang", "kash", "-c", source],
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
      r.exit !== 0 && output.includes("call f · <command:1>:4:9"),
      "trace-frame-display-column-after-tab",
      `expected trace call frame at display column 9, got exit ${r.exit} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
