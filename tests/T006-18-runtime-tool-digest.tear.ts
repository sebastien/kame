import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost(
  {
    Kamefile: "./out : ./in\n\t$ ./tool > $outputs[0]\n",
    in: "seed\n",
    tool: "#!/bin/sh\nprintf one\n",
  },
  { executable: ["tool"] },
);

const MTIME = 1000000000;
const ACTIONS: KameAction[] = [
  { op: "touch", path: "tool", mtime: MTIME },
  { op: "run", args: ["./out"] },
  { op: "write", path: "tool", content: "#!/bin/sh\nprintf two\n" },
  { op: "touch", path: "tool", mtime: MTIME },
  { op: "run", args: ["./out"] },
];

interface State {
  step: number;
}

export default test<KameAction, State, { kame: typeof kame }>({
  id: "T006-18-runtime-tool-digest",
  maxSteps: ACTIONS.length,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    const next = ACTIONS[w.state.step];
    return next ? [choice<KameAction>(next)] : [];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    const at = w.state.step;
    w.state.step += 1;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    const out = w.snapshots.kame.files.out;
    assert(r.exit === 0, "build-succeeded", `exit ${r.exit}: ${r.stderr}`);
    if (at === 1) {
      assert(out === "one", "first-build-output", JSON.stringify(out));
      return;
    }
    // The tool's bytes changed even though size, mtime and inode match.
    assert(out === "two", "tool-content-change-invalidates", `stale output ${JSON.stringify(out)}`);
  },
});
