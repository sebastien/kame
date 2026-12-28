import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T031-05-runtime-resource-glob-pattern",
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
          'write![resource["mem://ns/a%2Fb.txt"] "x"]',
          "-c",
          'write![resource["mem://ns/a.txt"] "y"]',
          "-c",
          'write![resource["mem://ns/sub/b.txt"] "z"]',
          "-c",
          '[text[read[resource["mem://ns/a%2Fb.txt"]]], wildcard[pattern["mem://ns/a%2Fb.txt"]], wildcard[pattern["mem://ns/sub/../*.txt"]]]',
        ],
      }),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const r = reply as KameReply;
    const want = '["x", [mem://ns/a/b.txt], [mem://ns/a.txt]]';
    assert(
      r.exit === 0 && r.stdout.trim() === want,
      "resource-glob-pattern-decodes-percent-and-normalizes-dotdot",
      `expected ${want}, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr.slice(0, 200))}`,
    );
  },
});
