import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});

const script =
  "gen[] =\n" +
  "\tyield 1\n" +
  'finally![([] => gen[]) ([] => out!["CLEAN"])]\n';

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T043-02-lang-finally-stream",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "run", "--allow-run", "--allow-read", "--allow-write", "--allow-env", "-l", "kash", "-c", script],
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
      r.exit !== 0 && r.stderr.includes("EXPR_INVALID"),
      "finally-rejects-open-stream-result",
      `expected EXPR_INVALID for open stream body result, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
