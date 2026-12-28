import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

function rejectsKdl(id: string, kdl: string) {
  const kame = kameHost({ "s.kdl": kdl });
  return test<KameAction, undefined, { kame: typeof kame }>({
    id,
    maxSteps: 2,
    hosts: { kame },
    choices(): Choice<KameAction>[] {
      return [
        choice<KameAction>({
          op: "run",
          args: [
            "do",
            "run",
            "--lang",
            "expr",
            "--allow-read",
            "-c",
            "parse-usage[text[read[./s.kdl]]]",
          ],
        }),
      ];
    },
    act(w, a) {
      w.hosts.kame.send(a);
    },
    reply(w, sent, reply) {
      const a = sent.action;
      if (a.op !== "run") return;
      const r = reply as { exit: number; stdout: string; stderr: string };
      assert(
        r.exit !== 0 && r.stderr.includes("PARSE_ERR"),
        "invalid-kdl-rejected",
        `exit ${r.exit}, stdout ${JSON.stringify(r.stdout)}, stderr ${JSON.stringify(r.stderr)}`,
      );
    },
  });
}

export const kdlLiteralNewline = rejectsKdl("T058-03-kash-kdl-literal-newline", 'bin "x\ny"\n');

export const kdlUnknownEscape = rejectsKdl("T058-03-kash-kdl-unknown-escape", 'bin "x"\nabout "\\q"\n');

export const kdlSurrogateEscape = rejectsKdl("T058-03-kash-kdl-surrogate-escape", 'bin "x"\nabout "\\u{D800}"\n');

export default kdlLiteralNewline;
