import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({ "x.km": "x = [1 # c\n\t+ 2]\n" });

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "T018-02-lang-fmt-comment-continuation",
  maxSteps: 2,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    if (w.state.step === 0) return [choice<KameAction>({ op: "run", args: ["do", "fmt", "-i", "x.km"] })];
    if (w.state.step === 1) return [choice<KameAction>({ op: "run", args: ["do", "parse", "--lang", "km", "--check", "x.km"] })];
    return [];
  },
  act(w, a) {
    w.state.step += 1;
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as KameReply;
    if (w.state.step === 1) {
      assert(r.exit === 0, "fmt-succeeded", `fmt failed: exit ${r.exit} stderr ${JSON.stringify(r.stderr)}`);
    }
    if (w.state.step === 2) {
      assert(
        r.exit === 0,
        "formatted-comment-continuation-reparses",
        `fmt produced unparseable source: exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
      );
    }
  },
});
