import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({ "m.kash": 'out!["ran"]\n' });

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T055-05-kash-source-redirection",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "run", "--allow-run", "--allow-read", "--allow-write", "--allow-env", "-l", "kash", "-c", "$ source ./m.kash > ./out"],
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
    const snap = w.snapshots.kame;
    assert(
      r.exit !== 0 && snap.files.out === undefined,
      "source-rejects-redirection-before-effects",
      `expected source redirection rejection with no ./out file, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)} out ${JSON.stringify(snap.files.out)}`,
    );
  },
});
