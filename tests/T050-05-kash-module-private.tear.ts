import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({
  "lib.kash": 'greet[n] = "hi ${n}"\nsecret[] = "s"\nexport greet\n',
  "use.kash": "m = import[./lib.kash]\nout![m.secret[]]\n",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T050-05-kash-module-private",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "run", "--allow-run", "--allow-read", "--allow-write", "--allow-env", "./use.kash"],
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
      r.exit !== 0 && r.stderr.includes("REF_MISSING"),
      "private-module-application-reports-ref-missing",
      `expected REF_MISSING for private module member, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
