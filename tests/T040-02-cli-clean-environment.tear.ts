import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "default : ./out\n" +
    "./out : ./input\n" +
    "\t$ cp $inputs[0] $outputs[0]\n",
  input: "seed\n",
});

const BASE: Record<string, string> = { PWD: "/one", SHLVL: "1", _: "/bin/one" };
const VARIANTS: Record<string, string>[] = [
  BASE,
  { ...BASE, PWD: "/two" },
  { ...BASE, SHLVL: "2" },
  { ...BASE, _: "/bin/two" },
  { ...BASE, TERM: "xterm-256color" },
  { ...BASE, COLUMNS: "100" },
  { ...BASE, OLDPWD: "/old" },
];

interface State {
  built: boolean;
}

function report(snap: { stdout: string }) {
  return JSON.parse(snap.stdout) as {
    entries: { path: string; state: string; reason: string }[];
    removed: number;
  };
}

export default test<KameAction, State, { kame: typeof kame }>({
  id: "T040-02-cli-clean-environment",
  maxSteps: 5,
  hosts: { kame },
  state: () => ({ built: false }),
  choices(): Choice<KameAction>[] {
    const out: Choice<KameAction>[] = [
      choice<KameAction>({ op: "run", args: ["default"], env: BASE }, 2),
    ];
    for (const env of VARIANTS) {
      out.push(choice<KameAction>({ op: "run", args: ["do", "clean", "--json"], env }, 2));
    }
    return out;
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const snap = w.snapshots.kame;
    const r = reply as { exit: number; stdout: string; stderr: string };
    assert(r.exit === 0, "command-succeeded", `exit ${r.exit}: ${r.stderr}`);
    if (a.args.includes("default")) {
      w.state.built = true;
      assert(snap.files.out === "seed\n", "built-output");
      return;
    }
    if (a.args.includes("clean")) {
      const rep = report(snap);
      if (w.state.built) {
        assert(rep.removed === 1, "volatile-env-clean", JSON.stringify(rep));
        assert(snap.files.out === undefined, "cleaned-output");
        w.state.built = false;
      }
    }
  },
});
