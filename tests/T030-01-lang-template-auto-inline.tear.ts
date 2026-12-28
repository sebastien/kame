import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});
const source = "<p><!-- @if true -->yes<!-- @end for --></p>\n";

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T030-01-lang-template-auto-inline",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "parse", "--lang", "template", "--json", "-c", source],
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
      r.exit !== 0 && output.includes("TPL_BLOCK"),
      "inline-template-auto-style-diagnoses-mismatched-end",
      `expected TPL_BLOCK for inline HTML directive with auto style, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
