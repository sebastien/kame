import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  ".kame/cache/tasks/a.kmkr": "task",
  ".kame/cache/file-context/state.log": "file",
  ".kame/cache/host/hostrec": "host",
  ".kame/cache/timing/times": "times",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T008-09-cache-clean-records",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["do", "cache", "clean", "--json"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    const result = JSON.parse(r.stdout) as { removed: number };
    assert(
      result.removed === 4,
      "cache-clean-removes-host-and-timing",
      `expected all four managed regular files removed, got ${JSON.stringify(result)}`,
    );
  },
});
