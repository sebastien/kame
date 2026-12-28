import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});

const source =
  "x = [1111111111, 2222222222, 3333333333, 4444444444, 5555555555, 6666666666, 7777777777, 8888888888]\n";

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T018-03-lang-fmt-indent-spaces",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "fmt", "--lang", "km", "--indent", "spaces", "-c", source],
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
      r.exit === 0 && !r.stdout.includes("\t") && r.stdout.startsWith("x =\n    [\n        1111111111\n"),
      "fmt-indent-spaces-emits-spaces",
      `expected expanded definition indented with four spaces, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
