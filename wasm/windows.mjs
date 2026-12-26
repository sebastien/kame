// What the module must not notice of Windows. It knows one tree of files, so
// drives appear below the root: `C:\Users\me` is `/c/Users/me`.
//
// All of it is plain text work, so that it can be tested anywhere.

const DRIVE = /^([A-Za-z]):(?=[\\/]|$)/;
const PLACE = /^\/([A-Za-z])(?=\/|$)/;

/** A path of the module as Windows spells it; `temp` is where `/tmp` is. */
export function toHost(s, temp = "C:\\Windows\\Temp") {
  if (s === "/dev/null") return "\\\\.\\nul";
  if (s === "/tmp" || s.startsWith("/tmp/")) return temp + s.slice(4).replaceAll("/", "\\");
  const m = PLACE.exec(s);
  if (m) return `${m[1].toUpperCase()}:${s.slice(2).replaceAll("/", "\\") || "\\"}`;
  return s.replaceAll("/", "\\");
}

/** A path of Windows as the module spells it. */
export function toModule(s) {
  const t = s.replace(/^\\\\\?\\(?=[A-Za-z]:)/, "");
  const m = DRIVE.exec(t);
  return (m ? `/${m[1].toLowerCase()}${t.slice(2)}` : t).replaceAll("\\", "/").replace(/(?<=.)\/$/, "");
}

/** The environment of the module: names in capitals, lists with colons. */
export function envIn(env) {
  const out = {};
  for (const [k, v] of Object.entries(env)) out[k.toUpperCase() === "PATH" ? "PATH" : k] = v;
  out.PATH = (out.PATH ?? "").split(";").filter(Boolean).map((s) => toModule(s.replaceAll('"', ""))).join(":");
  const home = out.HOME ?? env.USERPROFILE;
  if (home) out.HOME = toModule(home);
  for (const k of ["PWD", "TMPDIR"]) if (out[k]) out[k] = toModule(out[k]);
  return out;
}

/** The environment of a program that the module starts. */
export function envOut(env, temp) {
  const out = { ...env };
  if (out.PATH !== undefined) out.PATH = out.PATH.split(":").filter(Boolean).map((s) => toHost(s, temp)).join(";");
  for (const k of ["HOME", "PWD", "TMPDIR"]) if (out[k]) out[k] = toHost(out[k], temp);
  return out;
}

const ENDINGS = [".com", ".exe", ".bat", ".cmd"];

/** Whether Windows can start `file`; its files have no such permission. */
export const starts = (file) => ENDINGS.includes(/\.[^.\\/]*$/.exec(file)?.[0].toLowerCase());

/** `file` with the ending that Windows adds to the names of programs. */
export function withEnding(file, exists) {
  if (exists(file)) return file;
  return ENDINGS.map((s) => file + s).find(exists) ?? file;
}

const quoted = (s) => `"${s.replace(/(\\*)"/g, '$1$1\\"').replace(/(\\*)$/, "$1$1")}"`;

/** File, arguments and options of `spawn`; scripts need their interpreter. */
export function command(file, args, temp) {
  const own = args.map((s) => (PLACE.test(s) && s.length > 2 ? toHost(s, temp).replaceAll("\\", "/") : s));
  if (!/\.(bat|cmd)$/i.test(file)) return { file, args: own, more: {} };
  // `cmd` reads its line twice, so what it treats as syntax is escaped twice.
  const line = [quoted(file), ...own.map(quoted)].map((s) => s.replace(/[()%!^"<>&|]/g, "^$&").replace(/[()%!^"<>&|]/g, "^$&"));
  line[0] = quoted(file).replace(/[()%!^"<>&|]/g, "^$&");
  return { file: "cmd.exe", args: ["/d", "/s", "/c", `"${line.join(" ")}"`], more: { windowsVerbatimArguments: true } };
}
