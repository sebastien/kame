import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    'service d : ; {shell = "sh", restart = {attempts = 1, backoff-ms = 10}, stop = {grace-ms = 50}}\n' +
    "\tprintf x >> starts\n" +
    "\tsleep 0.03\n" +
    "\texit 0\n" +
    'consumer : d ; {shell = "sh"}\n' +
    "\tsleep 0.3\n" +
    "\ttouch ok\n",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T024-01-runtime-service-exit-zero",
  maxSteps: 2,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["consumer"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const snap = w.snapshots.kame;
    const r = reply as { exit: number; stderr: string };
    const starts = snap.files.starts?.length ?? 0;
    assert(
      starts >= 2 || r.exit !== 0,
      "service-exit-restarts-or-fails",
      `exit ${r.exit}, starts ${starts}, ok ${snap.files.ok !== undefined}: ${r.stderr}`,
    );
  },
});
