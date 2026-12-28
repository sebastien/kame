import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "for src in files[./src/*.txt]\n" +
    "\t./build/${basename[src]}.out : ./input\n" +
    "\t\t$ cp ./input $outputs[0]\n" +
    "default : ./build/a.txt.out\n",
  input: "seed\n",
  "src/a.txt": "A\n",
});

export default test<KameAction, { step: number }, { kame: typeof kame }>({
  id: "T040-05-cli-clean-declaration-block",
  maxSteps: 5,
  hosts: { kame },
  state: () => ({ step: 0 }),
  choices(w): Choice<KameAction>[] {
    if (w.state.step === 0) return [choice<KameAction>({ op: "run", args: ["default"] })];
    if (w.state.step === 1) return [choice<KameAction>({ op: "write", path: "src/b.txt", content: "B\n" })];
    if (w.state.step === 2) return [choice<KameAction>({ op: "run", args: ["do", "clean", "--json"] })];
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
    if (w.state.step === 1) assert(r.exit === 0, "build-succeeded", `exit ${r.exit}: ${r.stderr}`);
    if (w.state.step === 3) {
      const snap = w.snapshots.kame;
      const rep = JSON.parse(r.stdout) as {
        entries: { path: string; state: string; reason: string }[];
        contextBlocker?: { reason: string };
      };
      const entry = rep.entries.find((e) => e.path === "build/a.txt.out");
      assert(
        snap.files["build/a.txt.out"] === "seed\n" &&
          entry?.state === "preserved" &&
          entry?.reason === "context-unverifiable" &&
          rep.contextBlocker?.reason === "generated-declarations",
        "declaration-block-context-unverifiable",
        `clean removed output declared through a discovery declaration block: ${r.stdout}`,
      );
    }
  },
});
