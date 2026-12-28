import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

function checkFish(id: string, fish: string, expected: string) {
  const kame = kameHost({
    Kamefile:
      "default : ./result\n" +
      "./result = if parse-fish-completions[\"foo\" text[read[./c.fish]]] == " +
      expected +
      ' then "ok" else "bad"\n',
    "c.fish": fish,
  });
  return test<KameAction, undefined, { kame: typeof kame }>({
    id,
    maxSteps: 2,
    hosts: { kame },
    choices(): Choice<KameAction>[] {
      return [choice<KameAction>({ op: "run", args: ["--allow-read", "--allow-write", "default"] })];
    },
    act(w, a) {
      w.hosts.kame.send(a);
    },
    reply(w, sent, reply) {
      const a = sent.action;
      if (a.op !== "run") return;
      const r = reply as { exit: number; stderr: string };
      assert(r.exit === 0, "build-succeeded", `exit ${r.exit}: ${r.stderr}`);
      assert(w.snapshots.kame.files.result === "ok", "fish-parse-matches", JSON.stringify(w.snapshots.kame.files.result));
    },
  });
}

export const fishLineContinuation = checkFish(
  "T058-02-kash-fish-line-continuation",
  "complete -c foo -a one\\\ntwo\n",
  '{name = "foo", args = [{name = "argument", optional = true, variadic = true, choices = ["onetwo"]}]}',
);

export const fishArgumentDescription = checkFish(
  "T058-02-kash-fish-argument-description",
  'complete -c foo -a "one two" -d "pick one"\n',
  '{name = "foo", args = [{name = "argument", optional = true, variadic = true, choices = ["one", "two"], help = "pick one"}]}',
);

// fish expands `-a` when it completes, even within single quotes, so such a
// declaration is not static (058, Fish files).
export const fishQuotedVariable = checkFish(
  "T058-02-kash-fish-quoted-variable",
  "complete -c foo -a 'one $two'\ncomplete -c foo -a three\n",
  '{name = "foo", args = [{name = "argument", optional = true, variadic = true, choices = ["three"]}]}',
);

export const fishQuotedContinuation = checkFish(
  "T058-02-kash-fish-quoted-continuation",
  'complete -c foo -l x -d "line1\\\nline2"\n',
  '{name = "foo", flags = [{names = ["--x"], help = "line1line2"}]}',
);

export const fishRepeatedDeclaration = checkFish(
  "T058-02-kash-fish-repeated-declaration",
  'complete -c foo -l format -d "fmt"\ncomplete -c foo -l format -r -a "json text"\n',
  '{name = "foo", flags = [{names = ["--format"], help = "fmt", value = "value", choices = ["json", "text"]}]}',
);

export default fishLineContinuation;
