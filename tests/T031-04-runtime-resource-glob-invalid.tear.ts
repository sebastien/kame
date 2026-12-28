import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction, type KameReply } from "./ts/tear-kame-host";

const kame = kameHost({ "localhost/etc/x.txt": "leak" });

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T031-04-runtime-resource-glob-invalid",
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
          "--allow-read=.",
          "-c",
          'wildcard[pattern["file://localhost/etc/*.txt"]]',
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
      r.exit === 1 && r.stdout.trim() === "",
      "invalid-file-uri-pattern-is-rejected-not-local-glob",
      `expected rejection, got exit ${r.exit} stdout ${JSON.stringify(r.stdout)} stderr ${JSON.stringify(r.stderr.slice(0, 200))}`,
    );
  },
});
