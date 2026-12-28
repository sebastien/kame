import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "default : ./out\n" +
    "./out : ./input\n" +
    "\t$ cp $inputs[0] $outputs[0]\n",
  input: "seed\n",
});

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "T008-08-cache-timing-list",
  maxSteps: 4,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    if (w.state.step === 0) return [choice<KameAction>({ op: "run", args: ["default"] })];
    if (w.state.step === 1) return [choice<KameAction>({ op: "remove", path: ".kame/cache/file-context/state.log" })];
    if (w.state.step === 2) return [choice<KameAction>({ op: "run", args: ["do", "cache", "list", "--json"] })];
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
    assert(r.exit === 0, "setup-succeeded", `exit ${r.exit}: ${r.stderr}`);
    if (w.state.step === 3) {
      const rows = JSON.parse(r.stdout) as { backend: string; key: string; bytes: number }[];
      assert(
        rows.some((row) => row.backend === "timing"),
        "cache-list-includes-timing",
        `cache list omitted timing history: ${r.stdout}`,
      );
    }
  },
});
