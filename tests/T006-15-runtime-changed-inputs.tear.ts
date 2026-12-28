import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile: "./out : ./a ./x/../a\n\t$ printf '%s\\n' $changed-inputs > $outputs[0]\n",
  a: "a\n",
});

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T006-15-runtime-changed-inputs",
  maxSteps: 1,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [choice<KameAction>({ op: "run", args: ["./out"] })];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    if (sent.action.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    const out = w.snapshots.kame.files.out;
    assert(r.exit === 0, "build-succeeded", `exit ${r.exit}: ${r.stderr}`);
    // Both spellings name the same file resource, so it is one unique input.
    assert(out === "./a\n", "changed-inputs-unique-by-path", JSON.stringify(out));
  },
});
