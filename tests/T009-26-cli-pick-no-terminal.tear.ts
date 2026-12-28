import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost(
  {
    "Makefile.km": "default :\n\t$ true\n",
    "picker.sh": "#!/bin/sh\n/usr/bin/touch picker-ran\nexit 1\n",
  },
  { executable: ["picker.sh"] },
);

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T009-26-cli-pick-no-terminal",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: ["do", "pick", "--json", "--picker", "picker.sh"],
        env: { PATH: "." },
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
    const ran = w.snapshots.kame.files["picker-ran"] !== undefined;
    assert(
      r.exit === 2 && !ran && r.stderr === "",
      "pick-no-terminal-unavailable",
      `expected PICK_UNAVAILABLE exit 2 without running picker, got exit ${r.exit} ran=${ran} stdout ${JSON.stringify(r.stdout.slice(0, 200))} stderr ${JSON.stringify(r.stderr.slice(0, 120))}`,
    );
  },
});
