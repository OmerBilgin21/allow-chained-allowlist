import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { isToolCallEventType } from "@earendil-works/pi-coding-agent";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const BLOCKED_BASH: [RegExp, string][] = [
  [/--no-verify|\bcommit\b[^;&|]*\s-[a-zA-Z]*n\b/, "commits must go through the pre-commit gate, do not skip it"],
  [
    /hooksPath|\.git\/|FACTORY_OWNER|OVERRIDE/,
    "the git hooks and owner overrides belong to the user, leave them alone",
  ],
  [
    /scripts\/land|refs\/factory|\bmake\b[^;&|]*\b(land|approve)\b/,
    "approving specs and landing on main is the user's job",
  ],
  [/(^|[\s;&|(`])git(\s+-\S+)*\s+(config|push)\b/, "git config and git push are the user's job"],
  [/(^|[\s;&|(`])gh(\s|$)/, "the gh CLI is the user's job"],
];
const PROTECTED_WRITE = /(^|\/)(\.pi\/|\.git\/|scripts\/|tools\/guard\/|lint\/|Makefile$|\.golangci\.yml$)/;
const MAX_GATE_RETRIES = 5;
const GATE_TIMEOUT = 30 * 60 * 1000;

const tail = (text: string, lines = 60) => text.trimEnd().split("\n").slice(-lines).join("\n");

type Gate = { kind: "precommit" } | { kind: "verify"; branch: string };

export default function (pi: ExtensionAPI) {
  Reflect.deleteProperty(process.env, "FACTORY_OWNER");

  let gateRetries = 0;
  let lastGreenState = "";

  const run = async (cwd: string, command: string, args: string[], signal?: AbortSignal) => {
    const result = await pi.exec(command, args, { cwd, timeout: GATE_TIMEOUT, ...(signal ? { signal } : {}) });
    return { ok: result.code === 0, output: `${result.stdout}\n${result.stderr}` };
  };

  const git = async (cwd: string, args: string[]) => (await run(cwd, "git", args)).output.trim();

  const pendingGate = async (cwd: string): Promise<{ gate: Gate; key: string } | undefined> => {
    const head = await git(cwd, ["rev-parse", "HEAD"]);
    const status = await git(cwd, ["status", "--porcelain"]);
    const key = `${head}\n${status}`;
    if (key === lastGreenState) return undefined;
    if (status !== "") return { gate: { kind: "precommit" }, key };

    const branch = await git(cwd, ["branch", "--show-current"]);
    const main = await git(cwd, ["rev-parse", "main"]);
    if (!branch.startsWith("agent/") || head === main) return undefined;

    return { gate: { kind: "verify", branch }, key };
  };

  const runGate = async (cwd: string, gate: Gate, signal?: AbortSignal) => {
    if (gate.kind === "precommit") return run(cwd, "make", ["--no-print-directory", "precommit"], signal);

    const dir = mkdtempSync(join(tmpdir(), "factory-verify-"));
    try {
      const script = await run(cwd, "git", ["show", "main:scripts/verify"]);
      if (!script.ok) return script;
      writeFileSync(join(dir, "verify"), script.output);
      return await run(cwd, "bash", [join(dir, "verify"), gate.branch], signal);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  };

  pi.on("tool_call", (event) => {
    if (isToolCallEventType("bash", event)) {
      for (const [pattern, reason] of BLOCKED_BASH) {
        if (pattern.test(event.input.command)) return { block: true, reason: `Blocked: ${reason}.` };
      }
    }

    if (isToolCallEventType("write", event) || isToolCallEventType("edit", event)) {
      if (PROTECTED_WRITE.test(event.input.path)) {
        return { block: true, reason: "Blocked: this path belongs to the user or the harness, do not change it." };
      }
    }

    return undefined;
  });

  pi.on("agent_start", () => {
    gateRetries = 0;
  });

  pi.on("agent_before_settle", async (event, ctx: ExtensionContext) => {
    const pending = await pendingGate(ctx.cwd);
    if (!pending || gateRetries >= MAX_GATE_RETRIES) return undefined;

    const label = pending.gate.kind === "precommit" ? "make precommit" : `full verification of ${pending.gate.branch}`;
    if (ctx.hasUI) ctx.ui.setStatus("factory", `factory: running ${label}…`);
    const checked = await runGate(ctx.cwd, pending.gate, ctx.signal);
    if (ctx.hasUI) ctx.ui.setStatus("factory", undefined);

    if (checked.ok) {
      lastGreenState = pending.key;
      if (pending.gate.kind === "precommit") return undefined;
      return {
        entries: [
          ...event.entries,
          {
            type: "custom_message",
            customType: "factory-gate",
            content: `Verified: ${pending.gate.branch} passed the full gate. Ready to land: make land BRANCH=${pending.gate.branch}`,
            display: true,
          },
        ],
      };
    }

    gateRetries++;
    const what =
      pending.gate.kind === "precommit"
        ? "make precommit fails on your uncommitted changes"
        : `the full gate (guard from main + make check) fails on ${pending.gate.branch}`;
    return {
      entries: [
        ...event.entries,
        {
          type: "custom_message",
          customType: "factory-gate",
          content:
            `You are not done: ${what} (attempt ${String(gateRetries)}/${String(MAX_GATE_RETRIES)}). ` +
            `Fix the cause and commit, never the gate:\n\n${tail(checked.output)}`,
          display: true,
        },
      ],
      continue: true,
    };
  });
}
