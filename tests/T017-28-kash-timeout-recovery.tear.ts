import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});

const script = '$ timeout=0.1 sh -c "sleep 2" || printf fallback\n';

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T017-28-kash-timeout-recovery",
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
      r.exit !== 0 && r.stdout === "" && r.stderr.includes("RECIPE_TIMEOUT"),
      "timeout-does-not-select-or-fallback",
      `expected RECIPE_TIMEOUT exit != 0 with no fallback, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr)}`,
    );
  },
});
