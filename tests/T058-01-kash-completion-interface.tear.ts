import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile: "default :\n\t$ true\n",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T058-01-kash-completion-interface",
  maxSteps: 2,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["__complete", "", "--"],
        env: { KAME_COMPLETE: "1" },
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
    assert(r.exit === 0, "completion-succeeded", `exit ${r.exit}: ${r.stderr}`);
    assert(r.stdout.includes("--help"), "double-dash-prefix-lists-long-flags", JSON.stringify(r.stdout));
    assert(r.stdout.includes("--output"), "double-dash-prefix-lists-output-flag", JSON.stringify(r.stdout));
  },
});
