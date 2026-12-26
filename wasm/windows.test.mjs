// node --test wasm/windows.test.mjs
import test from "node:test";
import assert from "node:assert/strict";
import { toHost, toModule, envIn, envOut, starts, withEnding, command } from "./windows.mjs";

test("paths go both ways", () => {
  for (const [host, own] of [["C:\\Users\\me", "/c/Users/me"], ["D:\\", "/d"], ["src\\a.txt", "src/a.txt"], ["\\\\server\\share\\x", "//server/share/x"]]) {
    assert.equal(toModule(host), own);
    assert.equal(toHost(own), host);
  }
  assert.equal(toModule("\\\\?\\C:\\long"), "/c/long");
  assert.equal(toHost("/dev/null"), "\\\\.\\nul");
  assert.equal(toHost("/tmp/x/y", "C:\\T"), "C:\\T\\x\\y");
  // Only a single letter is a drive.
  assert.equal(toHost("/cc/x"), "\\cc\\x");
});

test("the environment has the names and lists of the module", () => {
  const env = envIn({ Path: 'C:\\bin;"D:\\my tools";', USERPROFILE: "C:\\Users\\me", OTHER: "C:\\x;y" });
  assert.deepEqual(env, { PATH: "/c/bin:/d/my tools", USERPROFILE: "C:\\Users\\me", OTHER: "C:\\x;y", HOME: "/c/Users/me" });
  assert.equal(envOut(env).PATH, "C:\\bin;D:\\my tools");
  assert.equal(envOut(env).HOME, "C:\\Users\\me");
});

test("programs are found without their ending", () => {
  const there = (s) => ["C:\\b\\git.exe", "C:\\b\\npm.cmd"].includes(s);
  assert.equal(withEnding("C:\\b\\git", there), "C:\\b\\git.exe");
  assert.equal(withEnding("C:\\b\\npm", there), "C:\\b\\npm.cmd");
  assert.equal(withEnding("C:\\b\\none", there), "C:\\b\\none");
  assert.ok(starts("C:\\b\\A.EXE") && !starts("C:\\b.exe\\readme"));
});

test("arguments of scripts are escaped for cmd", () => {
  assert.deepEqual(command("C:\\b\\git.exe", ["a b", "/c/x"]), { file: "C:\\b\\git.exe", args: ["a b", "C:/x"], more: {} });
  const { file, args, more } = command("C:\\b\\npm.cmd", ['x" & calc', "100%"]);
  assert.equal(file, "cmd.exe");
  assert.equal(more.windowsVerbatimArguments, true);
  // Every character that `cmd` would act on has its escape.
  assert.ok(!/(?<!\^)[&|<>%]/.test(args[3]));
});
