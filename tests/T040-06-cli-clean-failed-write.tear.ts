import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "default : ./a ./b\n" +
    "./a ./b : ./input\n" +
    '\twrite!["./side" "S"]\n' +
    '\twrite!["./a" "A"]\n',
  input: "seed\n",
});

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "T040-06-cli-clean-failed-write",
  maxSteps: 3,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    if (w.state.step === 0) return [choice<KameAction>({ op: "run", args: ["default"] })];
    if (w.state.step === 1) return [choice<KameAction>({ op: "run", args: ["do", "clean", "--json"] })];
    return [];
  },
  act(w, a) {
    w.state.step += 1;
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const r = reply as { exit: number; stdout: string; stderr: string };
    if (w.state.step === 1) assert(r.exit !== 0, "grouped-production-fails", `expected failure: ${r.stderr}`);
    if (w.state.step === 2) {
      const rep = JSON.parse(r.stdout) as {
        entries: { path: string; state: string; reason: string }[];
      };
      const entry = rep.entries.find((e) => e.path === "side");
      assert(
        entry?.state === "preserved" && entry?.reason === "uncertain-production",
        "failed-group-explicit-write-uncertain",
        `explicit write modified by failed production was not recorded uncertain: ${r.stdout}`,
      );
    }
  },
});
