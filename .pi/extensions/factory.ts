import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { isToolCallEventType } from "@earendil-works/pi-coding-agent";

const BLOCKED_BASH: [RegExp, string][] = [
  [/--no-verify|\bcommit\b[^;&|]*\s-[a-zA-Z]*n\b/, "commits must go through the pre-commit gate, do not skip it"],
  [/hooksPath|\.git\/|FACTORY_OWNER/, "the git hooks and owner override belong to the user, leave them alone"],
  [/(^|[\s;&|(`])git(\s+-\S+)*\s+(config|push)\b/, "git config and git push are the user's job"],
  [/(^|[\s;&|(`])gh(\s|$)/, "the gh CLI is the user's job"],
];
const PROTECTED_WRITE = /(^|\/)\.(pi|git)\//;
const MAX_GATE_RETRIES = 5;
const GATE_TIMEOUT = 20 * 60 * 1000;

const tail = (text: string, lines = 60) => text.trimEnd().split("\n").slice(-lines).join("\n");

export default function (pi: ExtensionAPI) {
  Reflect.deleteProperty(process.env, "FACTORY_OWNER");

  let gateRetries = 0;
  let lastGreenState = "";

  const run = async (cwd: string, command: string, args: string[], signal?: AbortSignal) => {
    const result = await pi.exec(command, args, { cwd, timeout: GATE_TIMEOUT, ...(signal ? { signal } : {}) });
    return { ok: result.code === 0, output: `${result.stdout}\n${result.stderr}` };
  };

  const workState = async (cwd: string) => {
    const head = await run(cwd, "git", ["rev-parse", "HEAD"]);
    const status = await run(cwd, "git", ["status", "--porcelain"]);
    return { key: `${head.output.trim()}\n${status.output.trim()}`, dirty: status.output.trim() !== "" };
  };

  pi.on("tool_call", (event) => {
    if (isToolCallEventType("bash", event)) {
      for (const [pattern, reason] of BLOCKED_BASH) {
        if (pattern.test(event.input.command)) return { block: true, reason: `Blocked: ${reason}.` };
      }
    }

    if (isToolCallEventType("write", event) || isToolCallEventType("edit", event)) {
      if (PROTECTED_WRITE.test(event.input.path)) {
        return { block: true, reason: "Blocked: .pi/ and .git/ belong to the user, do not change them." };
      }
    }

    return undefined;
  });

  pi.on("agent_start", () => {
    gateRetries = 0;
  });

  pi.on("agent_before_settle", async (event, ctx: ExtensionContext) => {
    const state = await workState(ctx.cwd);
    if (!state.dirty || state.key === lastGreenState || gateRetries >= MAX_GATE_RETRIES) return undefined;

    const checked = await run(ctx.cwd, "make", ["--no-print-directory", "precommit"], ctx.signal);
    if (checked.ok) {
      lastGreenState = (await workState(ctx.cwd)).key;
      return undefined;
    }

    gateRetries++;
    return {
      entries: [
        ...event.entries,
        {
          type: "custom_message",
          customType: "factory-gate",
          content:
            `You are not done: make precommit fails on your uncommitted changes ` +
            `(attempt ${String(gateRetries)}/${String(MAX_GATE_RETRIES)}). ` +
            `Fix the cause, never the gate:\n\n${tail(checked.output)}`,
          display: true,
        },
      ],
      continue: true,
    };
  });
}
