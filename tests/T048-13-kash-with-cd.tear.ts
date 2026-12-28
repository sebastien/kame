import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({ "a/b/.keep": "" });

const script =
  "with cwd=./a\n" +
  "\t$ pwd\n" +
  "\t$ cd ./b\n" +
  "\t$ pwd\n";

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T048-13-kash-with-cd",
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
      r.exit === 0 && r.stdout.endsWith("/a/b\n"),
      "with-cwd-cd-resolves-relative-to-effective-cwd",
      `expected exit 0 with pwd ending /a/b, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
