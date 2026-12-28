import { assert, choice, test, type Choice } from "@anomaly/tear/mbt";
import { kameHost, type KameAction } from "./ts/tear-kame-host";

function singleRun(id: string, initial: Record<string, string>, target: string, extraAssert: (files: Record<string, string>) => void) {
  const kame = kameHost(initial);
  return test<KameAction, undefined, { kame: typeof kame }>({
    id,
    maxSteps: 2,
    hosts: { kame },
    choices(): Choice<KameAction>[] {
      return [choice<KameAction>({ op: "run", args: [target] })];
    },
    act(w, a) {
      w.hosts.kame.send(a);
    },
    reply(w, sent, reply) {
      const a = sent.action;
      if (a.op !== "run") return;
      const snap = w.snapshots.kame;
      const r = reply as { exit: number; stderr: string };
      extraAssert(snap.files);
      assert(r.exit !== 0, "invalid-service-metadata-rejected", `exit 0: ${snap.stderr}`);
    },
  });
}

export const serviceUnknownField = singleRun(
  "T024-03-runtime-service-unknown-field",
  {
    Kamefile:
      'pre : ; {shell = "sh"}\n\ttouch pre-ran\n' +
      'service d : pre ; {bogus = 1, shell = "sh"}\n\ttouch service-started\n',
  },
  "d",
  (files) => {
    assert(files["pre-ran"] === undefined, "prerequisite-did-not-run", "pre-ran exists");
    assert(files["service-started"] === undefined, "service-did-not-start", "service-started exists");
  },
);

export const serviceFieldOnFileRule = singleRun(
  "T024-03-runtime-service-field-file-rule",
  {
    Kamefile:
      './out : ; {ready = {argv = ["true"]}}\n' +
      "\t$ touch $outputs[0]\n",
  },
  "./out",
  (files) => assert(files.out === undefined, "file-output-did-not-exist", "out exists"),
);

export const serviceFieldOnTask = singleRun(
  "T024-03-runtime-service-field-task",
  {
    Kamefile:
      'task : ; {ready = {argv = ["true"]}}\n' +
      "\t$ touch ran\n",
  },
  "task",
  (files) => assert(files.ran === undefined, "task-did-not-run", "ran exists"),
);

export const serviceFieldOnCachedTask = singleRun(
  "T024-03-runtime-service-field-cached",
  {
    Kamefile:
      'pre : ; {shell = "sh"}\n\ttouch pre-ran\n' +
      'cached d : pre ; {ready = {argv = ["true"]}}\n\t$ touch ran\n',
  },
  "d",
  (files) => {
    assert(files["pre-ran"] === undefined, "cached-prerequisite-did-not-run", "pre-ran exists");
    assert(files.ran === undefined, "cached-task-did-not-run", "ran exists");
  },
);

export default serviceUnknownField;
