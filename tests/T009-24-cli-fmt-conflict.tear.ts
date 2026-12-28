import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T009-24-cli-fmt-conflict",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "fmt", "--json", "-o", "text", "--lang", "expr", "-c", "42"],
      }),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    assert(
      r.exit === 2 && (r.stdout + r.stderr).includes("OPT_CONFLICT"),
      "conflicting-output-mode-rejected",
      `expected OPT_CONFLICT exit 2, got exit ${r.exit} stdout ${JSON.stringify(r.stdout.slice(0, 200))} stderr ${JSON.stringify(r.stderr.slice(0, 120))}`,
    );
  },
});
