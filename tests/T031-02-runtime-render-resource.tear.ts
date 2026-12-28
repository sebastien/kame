import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T031-02-runtime-render-resource",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({
        op: "run",
        args: [
          "do",
          "run",
          "--lang",
          "expr",
          "--allow-write=mem://ns/",
          "--allow-read=mem://ns/",
          "-c",
          'write![resource["mem://ns/t.kmt"] "Hi @{name}"]',
          "-c",
          'render[{name = "Ada"} resource["mem://ns/t.kmt"]]',
        ],
      }),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const r = reply as KameReply;
    assert(
      r.exit === 0 && r.stdout.trim() === '"Hi Ada"',
      "render-accepts-resource-path-through-grants-and-host",
      `expected "Hi Ada", got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr.slice(0, 200))}`,
    );
  },
});
