import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

interface Case {
  code: string;
  wantExit: number;
  wantStdout?: string;
  wantCode?: string;
}

const stripNewline = (s: string) => (s.endsWith("\n") ? s.slice(0, -1) : s);

function controlTest(id: string, cases: Case[]) {
  const kame = kameHost({});
  return test<KameAction, undefined, { kame: typeof kame }>({
    id,
    maxSteps: 4,
    hosts: { kame },
    choices(): Choice<KameAction>[] {
      return cases.map((c) =>
        choice<KameAction>({
          op: "run",
          args: ["do", "run", "--lang", "expr", "-c", c.code],
        }),
      );
    },
    act(w, a) {
      w.hosts.kame.send(a);
    },
    reply(w, sent, reply) {
      const a = sent.action;
      if (a.op !== "run") return;
      const code = a.args[a.args.length - 1];
      const c = cases.find((x) => x.code === code);
      if (!c) return;
      const r = reply as { exit: number; stdout: string; stderr: string };
      const problems: string[] = [];
      if (r.exit !== c.wantExit) problems.push(`exit ${r.exit} (want ${c.wantExit})`);
      if (c.wantStdout !== undefined && stripNewline(r.stdout) !== c.wantStdout) {
        problems.push(`stdout ${JSON.stringify(r.stdout)} (want ${JSON.stringify(c.wantStdout)})`);
      }
      if (c.wantCode !== undefined && !r.stderr.includes(`[${c.wantCode}]`)) {
        problems.push(`stderr missing [${c.wantCode}]`);
      }
      assert(problems.length === 0, "control-invariant", `${c.code}: ${problems.join("; ")}`);
    },
  });
}

export const numericControls = controlTest("T007-17-lib-controls-numeric", [
  { code: "1 + 2 * 3", wantExit: 0, wantStdout: "7" },
  { code: "5 / 2", wantExit: 0, wantStdout: "2.5" },
  { code: "-5 % 2", wantExit: 0, wantStdout: "-1" },
  { code: "9007199254740993 > 9007199254740992.0", wantExit: 0, wantStdout: "true" },
  { code: "eq?[9007199254740993 9007199254740992.0]", wantExit: 0, wantStdout: "false" },
  { code: 'eq?[./a "./a"]', wantExit: 1, wantCode: "EXPR_INVALID" },
  { code: "get[\"missing\" 42 {a=1}]", wantExit: 0, wantStdout: "42" },
  { code: "sorted[[3, 1, 2]]", wantExit: 0, wantStdout: "[1, 2, 3]" },
  { code: 'unique[["a", "b", "a"]]', wantExit: 0, wantStdout: '["a", "b"]' },
]);

export const libraryControls = controlTest("T007-17-lib-controls-library", [
  { code: 'join["," ["a", "b"]]', wantExit: 0, wantStdout: '"a,b"' },
  { code: 'split["-" "a--b-"]', wantExit: 0, wantStdout: '["a", "", "b", ""]' },
  { code: "map[([x] => x + 1) [1, 2]]", wantExit: 0, wantStdout: "[2, 3]" },
  { code: "filter[[1] [[1], [2], [1.0]]]", wantExit: 0, wantStdout: "[[1], [1.0]]" },
  { code: 'put["a" nil {a=1, b=2}]', wantExit: 0, wantStdout: "{a = nil, b = 2}" },
  { code: "merge[{a=1, b=2} {b=3, c=4}]", wantExit: 0, wantStdout: "{a = 1, b = 3, c = 4}" },
  { code: "keys[{b=2, a=1}]", wantExit: 0, wantStdout: '["b", "a"]' },
  { code: 'get["z" 42 {}]', wantExit: 0, wantStdout: "42" },
  { code: 'sub-token["cat" "dog" "cat dog"]', wantExit: 0, wantStdout: '"dog dog"' },
  { code: 'strip["  x  "]', wantExit: 0, wantStdout: '"x"' },
  { code: 'bind[./build/{x}.o {x="a"}]', wantExit: 0, wantStdout: "./build/a.o" },
  { code: "capture[./src/{x:*}.c ./src/main.c]", wantExit: 0, wantStdout: '{x = "main"}' },
  { code: "subst[./src/{x:*}.c ./out/{x}.o ./src/a.c]", wantExit: 0, wantStdout: "./out/a.o" },
  { code: "match?[./*.c ./a.c]", wantExit: 0, wantStdout: "true" },
  { code: 'pattern?[eval[fmt[pattern["./*.c"]]]]', wantExit: 0, wantStdout: "true" },
]);

export const templatePatternControls = controlTest("T007-17-lib-controls-template-pattern", [
  { code: "capture[./src/{x:*}/{y:*}.c ./src/a/b.c]", wantExit: 0, wantStdout: '{x = "a", y = "b"}' },
  { code: 'bind[pattern["a/{x}.o"] {x="v"}]', wantExit: 0, wantStdout: '"a/v.o"' },
  { code: "match?[./{*}.{*} ./foo.txt]", wantExit: 0, wantStdout: "true" },
  { code: "subst[./journal/{name:*} ./{name} [./journal/a, ./other]]", wantExit: 0, wantStdout: "[./a, ./other]" },
  { code: 'render[{name="Ada"} "plain" "Hi @{name}"]', wantExit: 0, wantStdout: '"Hi Ada"' },
  { code: 'render[{x=1} "plain" "@{x}"]', wantExit: 0, wantStdout: '"1"' },
  { code: 'pattern?[pattern["./*.c"]]', wantExit: 0, wantStdout: "true" },
  { code: "match?[./*.c ./a.h]", wantExit: 0, wantStdout: "false" },
]);
