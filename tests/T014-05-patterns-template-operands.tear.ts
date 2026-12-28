import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

interface Case {
  code: string;
  assertion: string;
  wantExit?: number;
  wantStdout?: string;
  wantCode?: string;
}

const stripNewline = (s: string) => (s.endsWith("\n") ? s.slice(0, -1) : s);

function exprTest(id: string, cases: Case[]) {
  const kame = kameHost({});
  return test<KameAction, undefined, { kame: typeof kame }>({
    id,
    maxSteps: 3,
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
      if (c.wantExit !== undefined && r.exit !== c.wantExit) {
        problems.push(`exit ${r.exit} (want ${c.wantExit})`);
      }
      if (c.wantStdout !== undefined && stripNewline(r.stdout) !== c.wantStdout) {
        problems.push(`stdout ${JSON.stringify(r.stdout)} (want ${JSON.stringify(c.wantStdout)})`);
      }
      if (c.wantCode !== undefined && !r.stderr.includes(`[${c.wantCode}]`)) {
        problems.push(`stderr missing [${c.wantCode}]: ${JSON.stringify(r.stderr.split("\n").slice(0, 2).join(" | "))}`);
      }
      assert(problems.length === 0, c.assertion, `${c.code}: ${problems.join("; ")}`);
    },
  });
}

export const fmtPathPattern = exprTest("T014-05-patterns-fmt-path", [
  {
    code: 'pattern?[eval[fmt[pattern["./a b/*.c"]]]]',
    assertion: "fmt-path-pattern-roundtrips",
    wantExit: 0,
    wantStdout: "true",
  },
  {
    code: 'pattern?[eval[fmt[pattern["foo://bar"]]]]',
    assertion: "fmt-path-pattern-roundtrips",
    wantExit: 0,
    wantStdout: "true",
  },
]);

export const matchTemplateOperand = exprTest("T014-05-patterns-template-match", [
  {
    code: 'match?[pattern["a/{x}"] "a/b"]',
    assertion: "template-pattern-rejected-with-pat-invalid",
    wantExit: 1,
    wantCode: "PAT_INVALID",
  },
  {
    code: 'capture[pattern["a/{x}"] "a/b"]',
    assertion: "template-pattern-rejected-with-pat-invalid",
    wantExit: 1,
    wantCode: "PAT_INVALID",
  },
]);

export const substPatternExpansion = exprTest("T014-05-patterns-subst-expansion", [
  {
    code: "subst[./src/{x:*}.c ./out/*.c ./src/a.c]",
    assertion: "subst-rejects-path-pattern-expansion",
    wantExit: 1,
    wantCode: "PAT_INVALID",
  },
  {
    code: "subst[./src/{x:*}.c ./out/{x:*}.c ./src/a.c]",
    assertion: "subst-rejects-path-pattern-expansion",
    wantExit: 1,
    wantCode: "PAT_INVALID",
  },
]);

export const renderTwoArgumentOrder = exprTest("T014-05-patterns-render-order", [
  {
    code: 'render["plain" {x=1}]',
    assertion: "render-two-arg-leading-string-is-style",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);

export const templateForDestructure = exprTest("T014-05-patterns-template-for", [
  {
    code: 'render[{xs=[[1]]} "plain" """@for a b in xs\n@{a}-@{b}\n@end\n"""]',
    assertion: "template-for-destructuring-enforces-arity",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
  {
    code: 'render[{xs=[[]]} "plain" """@for a rest... in xs\n@{a}\n@end\n"""]',
    assertion: "template-for-destructuring-enforces-arity",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);
