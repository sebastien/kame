import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});

const script =
  "gen[] =\n" +
  "\tdefer $ printf D\n" +
  "\tyield 1\n" +
  "for x in gen[]\n" +
  "\tdefer $ printf B\n" +
  '$ printf "Z"\n';

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T017-27-kash-defer-generator",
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
      r.exit === 0 && r.stdout === "DZB",
      "loop-defer-runs-at-invocation-end",
      `expected exit 0 stdout DZB, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
