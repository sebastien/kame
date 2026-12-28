import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    'service d : ; {shell = "sh", log-bytes = 8, stop = {grace-ms = 50}}\n' +
    "\twhile [ ! -f go ]; do sleep 0.01; done\n" +
    "\tprintf '%032d' 0\n" +
    "\tprintf '%032d' 0 >&2\n" +
    "\ttouch logs-written\n" +
    "\tsleep 0.2\n" +
    'consumer : d ; {shell = "sh"}\n' +
    "\ttouch go\n" +
    "\twhile [ ! -f logs-written ]; do sleep 0.01; done\n" +
    "\tsleep 0.1\n",
});

interface Event {
  type?: string;
  target?: string;
  data?: string;
}

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T024-02-runtime-service-log-bytes",
  maxSteps: 2,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["--json", "consumer"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stderr: string };
    assert(r.exit === 0, "build-succeeded", `exit ${r.exit}: ${r.stderr}`);
    const events = w.snapshots.kame.stdout
      .split("\n")
      .filter((line) => line.trim() !== "")
      .map((line) => JSON.parse(line) as Event);
    const streams = events.filter((e) => e.type === "stdout" || e.type === "stderr");
    assert(streams.length > 0, "service-output-present");
    for (const stream of streams) {
      const bytes = Buffer.byteLength(stream.data ?? "", "utf8");
      assert(bytes <= 8, "service-log-bounded", `${stream.type} event carried ${bytes} bytes`);
    }
  },
});
