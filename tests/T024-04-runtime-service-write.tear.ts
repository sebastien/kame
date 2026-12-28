import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    'service d : ; {shell = "kash"}\n' +
    '\twrite![./side "published"]\n',
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T024-04-runtime-service-write",
  maxSteps: 2,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["d"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const snap = w.snapshots.kame;
    const r = reply as { exit: number; stderr: string };
    assert(snap.files.side === undefined, "service-did-not-publish", "side exists");
    assert(r.exit !== 0, "service-write-rejected", `exit 0: ${snap.stderr}`);
  },
});
