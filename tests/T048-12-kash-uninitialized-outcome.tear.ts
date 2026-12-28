import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});

const script =
  "f[] =\n" +
  "\tg[] = x\n" +
  "\tr := $?(g[])\n" +
  "\tx := 1\n" +
  "\treturn r\n" +
  "out![f[]]\n";

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T048-12-kash-uninitialized-outcome",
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
      r.exit !== 0 && r.stderr.includes("BINDING_UNINITIALIZED"),
      "uninitialized-binding-propagates-through-outcome",
      `expected exit != 0 with BINDING_UNINITIALIZED, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
