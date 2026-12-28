import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T011-06-diag-unclosed-delimiter",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "parse", "--lang", "expr", "--json", "-c", "f[1"],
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
    let diags: { code?: string; message?: string }[] = [];
    try {
      const parsed = JSON.parse(r.stdout);
      if (Array.isArray(parsed)) diags = parsed.map((x) => x.diagnostic ?? x);
      else if (parsed.diagnostics) diags = parsed.diagnostics;
      else diags = [parsed.diagnostic ?? parsed];
    } catch {
      diags = [];
    }
    assert(
      r.exit === 1 && diags.length === 1 && diags[0].code === "PARSE_ERR" && (diags[0].message ?? "").includes("']'"),
      "single-eof-delimiter-diagnostic",
      `expected one missing-']' diagnostic, got ${diags.length} diagnostics: stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
