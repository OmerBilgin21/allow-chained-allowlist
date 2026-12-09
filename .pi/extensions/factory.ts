import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { isToolCallEventType } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";

const GIT_WRITE =
  /(^|[\s;&|(`])git(\s+(-C|-c)\s+\S+|\s+--?[\w-]+(=\S+)?)*\s+(commit|push|merge|rebase|reset|tag|checkout|switch|branch|stash|worktree|config|remote|update-ref|cherry-pick|revert|am|apply|clean|restore|rm|mv|add|fetch|pull|gc|prune|notes|replace|filter-branch)\b/;
const GH = /(^|[\s;&|(`])gh(\s|$)/;
const PROTECTED_WRITE = /(^|\/)\.pi\//;
const MAX_GATE_RETRIES = 5;
const GATE_TIMEOUT = 20 * 60 * 1000;
const SHIP_HINT =
  "Use the factory tools instead: factory_branch to start work, factory_commit to commit, factory_pr to push and open the PR.";

interface Run {
  ok: boolean;
  output: string;
}

const tail = (text: string, lines = 60) => text.trimEnd().split("\n").slice(-lines).join("\n");

const text = (message: string, isError = false) => ({
  content: [{ type: "text" as const, text: message }],
  details: {},
  isError,
});

export default function (pi: ExtensionAPI) {
  let gateRetries = 0;
  let lastGreenState = "";

  const run = async (cwd: string, command: string, args: string[], signal?: AbortSignal): Promise<Run> => {
    const result = await pi.exec(command, args, { cwd, timeout: GATE_TIMEOUT, ...(signal ? { signal } : {}) });
    return { ok: result.code === 0, output: `${result.stdout}\n${result.stderr}` };
  };

  const git = (cwd: string, args: string[], signal?: AbortSignal) =>
    run(cwd, "git", ["-c", "core.hooksPath=/dev/null", ...args], signal);

  const branch = async (cwd: string) => (await git(cwd, ["branch", "--show-current"])).output.trim();

  const workState = async (cwd: string) => {
    const head = await git(cwd, ["rev-parse", "HEAD"]);
    const status = await git(cwd, ["status", "--porcelain"]);
    return `${head.output.trim()}\n${status.output.trim()}`;
  };

  const gate = async (cwd: string, target: string, signal?: AbortSignal) => {
    await git(cwd, ["fetch", "--quiet", "origin", "main"], signal);
    return run(cwd, "make", [target, "GUARD_BASE=origin/main"], signal);
  };

  pi.on("tool_call", (event) => {
    if (isToolCallEventType("bash", event)) {
      const command = event.input.command;
      if (GIT_WRITE.test(command)) {
        return {
          block: true,
          reason: `git commands that change refs or the index are not available here. ${SHIP_HINT}`,
        };
      }
      if (GH.test(command)) {
        return { block: true, reason: `the gh CLI is not available here. ${SHIP_HINT}` };
      }
    }

    if (isToolCallEventType("write", event) || isToolCallEventType("edit", event)) {
      if (PROTECTED_WRITE.test(event.input.path)) {
        return { block: true, reason: ".pi/ is the factory harness, owned by the user. Do not change it." };
      }
    }

    return undefined;
  });

  pi.registerTool({
    name: "factory_branch",
    label: "Factory branch",
    description:
      "Start a new work branch agent/<name> from the latest origin/main. Uncommitted changes are carried over.",
    promptSnippet: "Start a work branch from origin/main",
    promptGuidelines: ["Use factory_branch before making changes when the current branch is main."],
    parameters: Type.Object({ name: Type.String({ pattern: "^[a-z0-9][a-z0-9-]*$" }) }),
    async execute(_id, params, signal, _onUpdate, ctx) {
      const fetched = await git(ctx.cwd, ["fetch", "--quiet", "origin", "main"], signal);
      if (!fetched.ok) return text(`fetch failed:\n${tail(fetched.output)}`, true);

      const created = await git(ctx.cwd, ["switch", "-c", `agent/${params.name}`, "origin/main"], signal);
      if (!created.ok) return text(`could not create the branch:\n${tail(created.output)}`, true);

      return text(`on branch agent/${params.name}, based on origin/main`);
    },
  });

  pi.registerTool({
    name: "factory_commit",
    label: "Factory commit",
    description:
      "Run the fast gate (make precommit: fmt, vet, lint, guard, tests) and, only if it passes, commit exactly the given paths with the given message.",
    promptSnippet: "Gate and commit the given paths",
    promptGuidelines: [
      "Use factory_commit for every commit; one commit per logical change, with a message that says why.",
      "When factory_commit reports a failing gate, fix the cause and call factory_commit again; never weaken tests or gates.",
    ],
    parameters: Type.Object({
      message: Type.String({ minLength: 10 }),
      paths: Type.Array(Type.String(), { minItems: 1 }),
    }),
    async execute(_id, params, signal, _onUpdate, ctx) {
      if ((await branch(ctx.cwd)) === "main")
        return text("refusing to commit on main, call factory_branch first", true);

      const checked = await gate(ctx.cwd, "precommit", signal);
      if (!checked.ok) return text(`gate failed, nothing committed:\n${tail(checked.output)}`, true);

      const added = await git(ctx.cwd, ["add", "--", ...params.paths], signal);
      if (!added.ok) return text(`git add failed:\n${tail(added.output)}`, true);

      const committed = await git(
        ctx.cwd,
        ["commit", "--no-verify", "-m", params.message, "--trailer", "Assisted-by: pi", "--", ...params.paths],
        signal,
      );
      if (!committed.ok) return text(`commit failed:\n${tail(committed.output)}`, true);

      lastGreenState = await workState(ctx.cwd);
      return text(tail(committed.output, 5));
    },
  });

  pi.registerTool({
    name: "factory_pr",
    label: "Factory PR",
    description:
      "Run the full gate (make check), then push the current branch and open a PR against main (or update the existing PR).",
    promptSnippet: "Gate, push and open a PR",
    promptGuidelines: ["Use factory_pr once all work is committed; the task is done only after factory_pr succeeds."],
    parameters: Type.Object({
      title: Type.String({ minLength: 5 }),
      body: Type.String({ minLength: 20 }),
    }),
    async execute(_id, params, signal, _onUpdate, ctx) {
      const current = await branch(ctx.cwd);
      if (current === "main" || current === "") return text("refusing to push main, call factory_branch first", true);

      const dirty = await git(ctx.cwd, ["status", "--porcelain"], signal);
      if (dirty.output.trim() !== "") return text(`uncommitted changes, commit them first:\n${dirty.output}`, true);

      const checked = await gate(ctx.cwd, "check", signal);
      if (!checked.ok) return text(`full gate failed, nothing pushed:\n${tail(checked.output)}`, true);

      const pushed = await git(ctx.cwd, ["push", "--quiet", "-u", "origin", `HEAD:refs/heads/${current}`], signal);
      if (!pushed.ok) return text(`push failed:\n${tail(pushed.output)}`, true);

      lastGreenState = await workState(ctx.cwd);

      const existing = await run(ctx.cwd, "gh", ["pr", "view", "--json", "url", "--jq", ".url"], signal);
      if (existing.ok && existing.output.trim() !== "") return text(`pushed, PR updated: ${existing.output.trim()}`);

      const opened = await run(
        ctx.cwd,
        "gh",
        ["pr", "create", "--base", "main", "--head", current, "--title", params.title, "--body", params.body],
        signal,
      );
      if (!opened.ok) return text(`push worked but PR creation failed:\n${tail(opened.output)}`, true);

      return text(`PR opened: ${tail(opened.output, 1)}`);
    },
  });

  pi.on("agent_start", () => {
    gateRetries = 0;
  });

  pi.on("agent_before_settle", async (event, ctx: ExtensionContext) => {
    const state = await workState(ctx.cwd);
    const changed = state !== lastGreenState && (await git(ctx.cwd, ["status", "--porcelain"])).output.trim() !== "";
    if (!changed || gateRetries >= MAX_GATE_RETRIES) return undefined;

    const checked = await gate(ctx.cwd, "precommit", ctx.signal);
    if (checked.ok) {
      lastGreenState = state;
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
            `You are not done: the gate (make precommit) fails on your uncommitted changes ` +
            `(attempt ${String(gateRetries)}/${String(MAX_GATE_RETRIES)}). ` +
            `Fix the cause, never the gate:\n\n${tail(checked.output)}`,
          display: true,
        },
      ],
      continue: true,
    };
  });
}
