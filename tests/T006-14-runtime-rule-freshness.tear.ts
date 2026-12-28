import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

const kame = kameHost({
  Kamefile:
    "default : ./out/a.txt ./out/b.txt\n" +
    "./out/{name}.txt : ./in/{name}.txt\n" +
    "\t$ cp $inputs[0] $outputs[0]\n",
  "in/a.txt": "a1\n",
  "in/b.txt": "b1\n",
});

const BUILD: Record<string, string> = {
  "build-a": "./out/a.txt",
  "build-b": "./out/b.txt",
  "build-all": "default",
};

export default test<KameAction, undefined, { kame: typeof kame }>({
  id: "T006-14-runtime-rule-freshness",
  maxSteps: 12,
  hosts: { kame },
  choices(): Choice<KameAction>[] {
    return [
      choice<KameAction>({ op: "write", path: "in/a.txt", content: "a2\n" }),
      choice<KameAction>({ op: "write", path: "in/b.txt", content: "b2\n" }),
      choice<KameAction>({ op: "write", path: "in/a.txt", content: "a1\n" }),
      choice<KameAction>({ op: "write", path: "in/b.txt", content: "b1\n" }),
      choice<KameAction>({ op: "remove", path: "in/a.txt" }),
      choice<KameAction>({ op: "remove", path: "in/b.txt" }),
      choice<KameAction>({ op: "remove", path: "out/a.txt" }),
      choice<KameAction>({ op: "remove", path: "out/b.txt" }),
      choice<KameAction>({ op: "write", path: "out/a.txt", content: "external\n" }),
      choice<KameAction>({ op: "run", args: ["./out/a.txt"] }),
      choice<KameAction>({ op: "run", args: ["./out/b.txt"] }),
      choice<KameAction>({ op: "run", args: ["default"] }),
      choice<KameAction>({ op: "run", args: ["--force", "./out/a.txt"] }),
      choice<KameAction>({ op: "run", args: ["--force", "./out/b.txt"] }),
    ];
  },
  act(w, a) {
    w.hosts.kame.send(a);
  },
  reply(w, sent, reply) {
    const a = sent.action;
    if (a.op !== "run") return;
    const snap = w.snapshots.kame;
    const r = reply as { exit: number };
    if (r.exit !== 0) return;
    const targets =
      a.args.includes("default")
        ? ["out/a.txt", "out/b.txt"]
        : a.args.filter((x) => x.startsWith("./out/")).map((x) => x.slice(2));
    for (const target of targets) {
      const input = target.replace(/^out\//, "in/");
      const want = snap.files[input];
      assert(want !== undefined, "build-succeeded-with-missing-input", `${target} built but ${input} is missing`);
      assert(snap.files[target] === want, "built-output-matches-input", `${target}: ${JSON.stringify(snap.files[target])} != ${JSON.stringify(want)}`);
    }
  },
});
