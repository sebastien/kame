import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  ".kame/cache/tasks/a.kmkr": "task",
  ".kame/cache/file-context/state.log": "file",
  ".kame/cache/host/hostrec": "host",
  ".kame/cache/timing/times": "times",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T008-10-cache-list-records",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["do", "cache", "list", "--json"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    const rows = JSON.parse(r.stdout) as { backend: string; key: string; bytes: number }[];
    assert(
      rows.length === 4 && rows.some((x) => x.key === "hostrec") && rows.some((x) => x.key === "times"),
      "cache-list-includes-host-and-timing",
      `expected host and timing records alongside task/file-context, got ${JSON.stringify(rows)}`,
    );
  },
});
