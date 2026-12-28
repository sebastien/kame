import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T049-03-kash-capture-limit",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: [
          "do",
          "run",
          "--lang",
          "expr",
          "--allow-run",
          "-c",
          'capture!["true" stdout=true stdoutLimit=2147483648]',
        ],
      }),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const r = reply as KameReply;
    assert(
      r.exit === 1 && r.stderr.includes("EXPR_INVALID"),
      "capture-limit-rejects-bound-above-2147483647",
      `expected EXPR_INVALID, got exit ${r.exit} stdout ${JSON.stringify(r.stdout.slice(0, 120))} stderr ${JSON.stringify(r.stderr.slice(0, 200))}`,
    );
  },
});
