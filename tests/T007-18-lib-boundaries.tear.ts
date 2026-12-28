import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

interface Case {
  code: string;
  assertion: string;
  lang?: string;
  allow?: string[];
  env?: Record<string, string>;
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
          args: [
            "do",
            "run",
            ...(c.allow ?? []).flatMap((a) => ["--allow-" + a]),
            "--lang",
            c.lang ?? "expr",
            "-c",
            c.code,
          ],
          ...(c.env ? { env: c.env } : {}),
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

const DUP = String.raw`parse-json["{\"a\":1,\"a\":2}"]`;

export const listSpreadNil = exprTest("T007-18-lib-list-spread-nil", [
  {
    code: "[...nil]",
    assertion: "list-spread-rejects-nil",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
  {
    code: "[1, ...nil, 2]",
    assertion: "list-spread-rejects-nil",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);

export const recordSpreadNil = exprTest("T007-18-lib-record-spread-nil", [
  {
    code: "{...nil, a=1}",
    assertion: "record-spread-rejects-nil",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);

export const filterPathString = exprTest("T007-18-lib-filter-path-string", [
  {
    code: 'filter[./a ["./a"]]',
    assertion: "filter-path-string-comparison-is-expr-invalid",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
  {
    code: 'filter-out["./a" [./a]]',
    assertion: "filter-path-string-comparison-is-expr-invalid",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);

export const duplicateRecordEquality = exprTest("T007-18-lib-duplicate-record-equality", [
  {
    code: `eq?[${DUP} ${DUP}]`,
    assertion: "duplicate-record-equality-is-expr-invalid",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
  {
    code: `${DUP} == ${DUP}`,
    assertion: "duplicate-record-equality-is-expr-invalid",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);

export const duplicateRecordHasKey = exprTest("T007-18-lib-duplicate-record-has-key", [
  {
    code: `has-key?["a" ${DUP}]`,
    assertion: "has-key-rejects-duplicate-record-keys",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);

export const duplicateRecordMap = exprTest("T007-18-lib-duplicate-record-map", [
  {
    code: `map[([x] => x) ${DUP}]`,
    assertion: "record-map-rejects-duplicate-keys",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);

export const sortedBooleans = exprTest("T007-18-lib-sorted-booleans", [
  {
    code: "sorted[[true, false]] == sorted[[false, true]]",
    assertion: "boolean-sort-is-order-independent",
    wantExit: 0,
    wantStdout: "true",
  },
  {
    code: "sorted[[true, false, true]] == sorted[[false, true, true]]",
    assertion: "boolean-sort-is-order-independent",
    wantExit: 0,
    wantStdout: "true",
  },
]);

export const envNameUnderscore = exprTest("T007-18-lib-env-name-underscore", [
  {
    code: "_00",
    assertion: "underscore-prefixed-name-is-not-env-name",
    allow: ["env=_00"],
    env: { _00: "secret" },
    wantExit: 1,
    wantCode: "REF_MISSING",
  },
  {
    code: "_A",
    assertion: "underscore-prefixed-name-is-not-env-name",
    allow: ["env=_A"],
    env: { _A: "secret" },
    wantExit: 1,
    wantCode: "REF_MISSING",
  },
]);

export const subTokenUnicode = exprTest("T007-18-lib-sub-token-unicode", [
  {
    code: 'sub-token["cat" "dog" "“cat”"]',
    assertion: "sub-token-unicode-non-word-boundaries",
    wantExit: 0,
    wantStdout: '"“dog”"',
  },
  {
    code: 'sub-token["cat" "dog" "🙂cat🙂"]',
    assertion: "sub-token-unicode-non-word-boundaries",
    wantExit: 0,
    wantStdout: '"🙂dog🙂"',
  },
]);

const NBSP = "\u00a0";
const EMSPACE = "\u2003";

export const stripUnicode = exprTest("T007-18-lib-strip-unicode", [
  {
    code: `eq?[strip["${NBSP}x${NBSP}"] "x"]`,
    assertion: "strip-removes-unicode-whitespace",
    wantExit: 0,
    wantStdout: "true",
  },
  {
    code: `eq?[strip["${EMSPACE}x${EMSPACE}"] "x"]`,
    assertion: "strip-removes-unicode-whitespace",
    wantExit: 0,
    wantStdout: "true",
  },
]);

export const bindNonTemplate = exprTest("T007-18-lib-bind-non-template", [
  {
    code: "bind[./*.c {}]",
    assertion: "bind-requires-path-template",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);

export const bindPositionalCapture = exprTest("T007-18-lib-bind-positional-capture", [
  {
    code: 'bind[pattern["a/{_0}.o"] {x="v"}]',
    assertion: "bind-rejects-positional-reference-from-record",
    wantExit: 1,
    wantCode: "PAT_INVALID",
  },
]);

export const bindCaptureKinds = exprTest("T007-18-lib-bind-capture-kinds", [
  {
    code: "bind[./a/{x} {x=true}]",
    assertion: "bind-capture-field-kinds-validated",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
  {
    code: "bind[./a/{x} {x=nil}]",
    assertion: "bind-capture-field-kinds-validated",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
  {
    code: "bind[./a/{x} {x=./b/*.c}]",
    assertion: "bind-capture-field-kinds-validated",
    wantExit: 1,
    wantCode: "EXPR_INVALID",
  },
]);
