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

export const divisionYieldsFloat = exprTest("T005-07-eval-division-float", [
  {
    code: "4 / 2",
    assertion: "division-exact-integer-yields-float",
    wantExit: 0,
    wantStdout: "2.0",
  },
  {
    code: "float?[4 / 2]",
    assertion: "division-exact-integer-yields-float",
    wantExit: 0,
    wantStdout: "true",
  },
  {
    code: "0 / 5",
    assertion: "division-exact-integer-yields-float",
    wantExit: 0,
    wantStdout: "0.0",
  },
]);

export const nonfiniteArithmetic = exprTest("T005-07-eval-nonfinite-arithmetic", [
  {
    code: "1e308 * 10",
    assertion: "nonfinite-arithmetic-result-is-expr-invalid",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
  {
    code: "1e308 + 1e308",
    assertion: "nonfinite-arithmetic-result-is-expr-invalid",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
  {
    code: "1e308 / 1e-308",
    assertion: "nonfinite-arithmetic-result-is-expr-invalid",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);

export default divisionYieldsFloat;
