import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});

const script =
  "x := 1\n" +
  "for i in [1, 2, 3]\n" +
  "\tx <- x + i\n" +
  "defer $ printf A\n" +
  "defer $ printf B\n" +
  '$ printf "M"\n' +
  "out![fmt[x]]\n" +
  '$ printf "hi" > ./out\n' +
  "out![text[read[./out]]]\n";

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T055-04-kash-language-sanity",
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
      r.exit === 0 && r.stdout === "M7hiBA",
      "sanity-eager-loop-defer-redirection",
      `expected exit 0 stdout M7hiBA, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
