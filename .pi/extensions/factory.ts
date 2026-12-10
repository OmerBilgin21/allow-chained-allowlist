import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { isToolCallEventType } from "@earendil-works/pi-coding-agent";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { isAbsolute, join, relative, resolve } from "node:path";

const BLOCKED_BASH: [RegExp, string][] = [
  [/--no-verify|\bcommit\b[^;&|]*\s-[a-zA-Z]*n\b/, "commits must go through the pre-commit gate, do not skip it"],
  [
    /hooksPath|\.git\/|FACTORY_OWNER|OVERRIDE/,
    "the git hooks and owner overrides belong to the user, leave them alone",
  ],
  [
    /scripts\/(land|approve)|refs\/factory|\bmake\b[^;&|]*\b(land|approve)\b/,
    "approving specs and landing on main is the user's job",
  ],
  [/(^|[\s;&|(`])git(\s+-\S+)*\s+(config|push)\b/, "git config and git push are the user's job"],
  [/(^|[\s;&|(`])gh(\s|$)/, "the gh CLI is the user's job"],
];
const RESEARCH_WRITES: RegExp[] = [
  /(^|[^0-9<>])>>?(?!&)(?!\s*\/dev\/null\b)/,
  /(^|[\s;&|(`])(rm|rmdir|mv|cp|touch|tee|mkdir|chmod|chown|ln|install|dd|truncate|patch|shred|xargs)\b/,
  /(^|[\s;&|(`])(sed|perl)\b[^;&|]*\s-i/,
  /(^|[\s;&|(`])go\s+(build|install|get|mod|generate|fmt|work|clean|tool)\b/,
  /(^|[\s;&|(`])(make|gofmt|golangci-lint|npm|npx|pip|cargo)\b/,
  /(^|[\s;&|(`])git(\s+-\S+)*\s+(?!(log|show|diff|grep|status|blame|ls-files|ls-tree|rev-parse|cat-file|describe|shortlog)\b)\S/,
];
const PROTECTED_WRITE = /(^|\/)(\.pi\/|\.git\/|scripts\/|tools\/guard\/|lint\/|Makefile$|\.golangci\.yml$)/;
const RESEARCH_ENTRY = "factory-research";
const REDTEAM_DIR = join(".factory", "redteam");
const MAX_GATE_RETRIES = 5;
const GATE_TIMEOUT = 30 * 60 * 1000;

const tail = (text: string, lines = 60) => text.trimEnd().split("\n").slice(-lines).join("\n");
const unquoted = (command: string) => command.replace(/'[^']*'|"(\\.|[^"\\])*"/g, "''");

type Gate = { kind: "precommit" } | { kind: "verify"; branch: string } | { kind: "spec"; dirs: string[] };
interface RedTeamTarget {
  name: string;
  kind: "spec" | "implementation";
}

const skillBody = (cwd: string, skill: string) =>
  readFileSync(join(cwd, ".pi", "skills", skill, "SKILL.md"), "utf8").replace(/^---\n[\s\S]*?\n---\n/, "");

export default function (pi: ExtensionAPI) {
  Reflect.deleteProperty(process.env, "FACTORY_OWNER");

  let gateRetries = 0;
  let lastGreenState = "";
  let researchId: string | undefined;
  let redteamFile: string | undefined;

  const run = async (cwd: string, command: string, args: string[], signal?: AbortSignal) => {
    const result = await pi.exec(command, args, { cwd, timeout: GATE_TIMEOUT, ...(signal ? { signal } : {}) });
    return { ok: result.code === 0, output: `${result.stdout}\n${result.stderr}` };
  };

  const git = async (cwd: string, args: string[]) => (await run(cwd, "git", args)).output.trim();

  const specDirs = (cwd: string, id: string) => {
    const root = join(cwd, "specs");
    if (!existsSync(root)) return [];
    return readdirSync(root)
      .filter((name) => name.startsWith(`${id}-`))
      .map((name) => join("specs", name));
  };

  const nextSpecId = (cwd: string) => {
    const root = join(cwd, "specs");
    const ids = existsSync(root) ? readdirSync(root).map((name) => Number.parseInt(name.slice(0, 3), 10)) : [];
    return String(Math.max(-1, ...ids.filter((id) => !Number.isNaN(id))) + 1).padStart(3, "0");
  };

  const showRole = (ctx: ExtensionContext) => {
    if (!ctx.hasUI) return;
    ctx.ui.setStatus("research", researchId ? `research: spec ${researchId}` : undefined);
    ctx.ui.setStatus("redteam", redteamFile ? `red team: ${redteamFile}` : undefined);
  };

  const setRole = (role: { research?: string; redteam?: string }, ctx: ExtensionContext) => {
    researchId = role.research;
    redteamFile = role.redteam;
    pi.appendEntry(RESEARCH_ENTRY, { id: researchId ?? null, redteam: redteamFile ?? null });
    showRole(ctx);
  };

  const branchSpecName = async (cwd: string) => {
    const branch = await git(cwd, ["branch", "--show-current"]);
    return branch.startsWith("agent/") ? branch.slice("agent/".length) : undefined;
  };

  const draftedSpecs = async (cwd: string) => {
    const status = await git(cwd, ["status", "--porcelain", "--untracked-files=all", "--", "specs/"]);
    const names = status
      .split("\n")
      .filter((line) => line !== "")
      .map((line) => line.slice(3).split("/")[1] ?? "");
    return [...new Set(names)].filter((name) => name !== "");
  };

  const redteamTarget = async (cwd: string, requested: string): Promise<RedTeamTarget | string> => {
    const branchName = await branchSpecName(cwd);
    if (branchName !== undefined) {
      if (!existsSync(join(cwd, "specs", branchName))) return `specs/${branchName} does not exist on this branch`;
      const head = await git(cwd, ["rev-parse", "HEAD"]);
      const approved = await run(cwd, "git", [
        "rev-parse",
        "--verify",
        "--quiet",
        `refs/factory/specs/agent/${branchName}`,
      ]);
      const kind = approved.ok && approved.output.trim() === head ? "spec" : "implementation";
      return { name: branchName, kind };
    }

    const drafts = await draftedSpecs(cwd);
    const name = requested !== "" ? requested : drafts.length === 1 ? drafts[0] : undefined;
    if (name === undefined) {
      return `expected exactly one drafted spec under specs/, found ${drafts.join(", ") || "none"}: use /redteam <id>-<slug>`;
    }
    if (!existsSync(join(cwd, "specs", name))) return `specs/${name} does not exist`;
    return { name, kind: "spec" };
  };

  const pendingGate = async (cwd: string): Promise<{ gate: Gate; key: string } | undefined> => {
    const head = await git(cwd, ["rev-parse", "HEAD"]);
    const status = await git(cwd, ["status", "--porcelain"]);
    const key = `${head}\n${status}`;
    if (key === lastGreenState || redteamFile !== undefined) return undefined;

    if (researchId !== undefined) {
      const dirs = specDirs(cwd, researchId);
      return dirs.length > 0 ? { gate: { kind: "spec", dirs }, key } : undefined;
    }

    if (status !== "") return { gate: { kind: "precommit" }, key };

    const branch = await git(cwd, ["branch", "--show-current"]);
    const main = await git(cwd, ["rev-parse", "main"]);
    if (!branch.startsWith("agent/") || head === main) return undefined;

    return { gate: { kind: "verify", branch }, key };
  };

  const runGate = async (cwd: string, gate: Gate, signal?: AbortSignal) => {
    if (gate.kind === "precommit") return run(cwd, "make", ["--no-print-directory", "precommit"], signal);
    if (gate.kind === "spec") return run(cwd, "go", ["run", "./tools/guard", "spec", ...gate.dirs], signal);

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

  pi.on("session_start", (_event, ctx) => {
    const saved = ctx.sessionManager
      .getBranch()
      .filter((entry) => entry.type === "custom" && entry.customType === RESEARCH_ENTRY)
      .map((entry) =>
        entry.type === "custom" ? (entry.data as { id?: unknown; redteam?: unknown } | undefined) : undefined,
      )
      .at(-1);
    researchId = typeof saved?.id === "string" ? saved.id : undefined;
    redteamFile = typeof saved?.redteam === "string" ? saved.redteam : undefined;
    showRole(ctx);
  });

  pi.registerCommand("research", {
    description: "Research an idea into a spec under specs/: /research <idea>, or /research off",
    handler: async (args, ctx) => {
      const idea = args.trim();
      if (idea === "off") {
        setRole({}, ctx);
        ctx.ui.notify("Research mode off", "info");
        return;
      }
      if (idea === "") {
        ctx.ui.notify(researchId ? `Researching spec ${researchId}` : "Usage: /research <idea>", "info");
        return;
      }

      const branchName = await branchSpecName(ctx.cwd);
      const id = researchId ?? branchName?.slice(0, 3) ?? nextSpecId(ctx.cwd);
      setRole({ research: id }, ctx);

      const where = branchName
        ? `Revise the approved spec in specs/${branchName}/ on this branch; the owner re-approves it afterwards.`
        : `Write the spec to specs/${id}-<slug>/ with a short kebab-case slug you choose.`;
      pi.sendUserMessage(
        `${skillBody(ctx.cwd, "research")}\n\n---\n\nResearch mode is on. Your spec id is ${id}. ${where}` +
          `\n\nThe idea:\n\n${idea}`,
      );
    },
  });

  pi.registerCommand("redteam", {
    description:
      "Attack the drafted spec, or the spec and its implementation on an agent/* branch: " +
      "/redteam [<id>-<slug>] [notes], /redteam off",
    handler: async (args, ctx) => {
      const input = args.trim();
      if (input === "off") {
        setRole({}, ctx);
        ctx.ui.notify("Red-team mode off", "info");
        return;
      }

      const [first = "", ...rest] = input.split(/\s+/);
      const named = /^\d{3}-[a-z0-9-]+$/.test(first);
      const notes = (named ? rest.join(" ") : input).trim();
      const target = await redteamTarget(ctx.cwd, named ? first : "");
      if (typeof target === "string") {
        ctx.ui.notify(`redteam: ${target}`, "error");
        return;
      }

      mkdirSync(join(ctx.cwd, REDTEAM_DIR), { recursive: true });
      const file = join(REDTEAM_DIR, `${target.name}-${target.kind}.md`);
      setRole({ redteam: file }, ctx);

      const scope =
        target.kind === "spec"
          ? `Your target is the spec in specs/${target.name}/ (not implemented yet; --decide runs today's engine).`
          : `Your target is the implementation of specs/${target.name}/ on this branch ` +
            `(see git diff main...HEAD; --decide runs the branch's engine).`;
      pi.sendUserMessage(
        `${skillBody(ctx.cwd, "redteam")}\n\n---\n\nRed-team mode is on, target: ${target.kind}. ${scope} ` +
          `Write your findings to ${file}.` +
          (notes !== "" ? `\n\nOwner's notes:\n\n${notes}` : ""),
      );
    },
  });

  pi.on("tool_call", (event, ctx) => {
    if (isToolCallEventType("bash", event)) {
      for (const [pattern, reason] of BLOCKED_BASH) {
        if (pattern.test(event.input.command)) return { block: true, reason: `Blocked: ${reason}.` };
      }
      const readOnly = researchId !== undefined || redteamFile !== undefined;
      if (readOnly && RESEARCH_WRITES.some((pattern) => pattern.test(unquoted(event.input.command)))) {
        const own = researchId !== undefined ? "spec files" : "your findings file";
        return {
          block: true,
          reason:
            `Blocked: this mode is read-only except for ${own}. Read, run --help/man, ` +
            `and check verdicts with go run . --decide; write ${own} with the write tool.`,
        };
      }
    }

    if (isToolCallEventType("write", event) || isToolCallEventType("edit", event)) {
      const path = event.input.path;
      if (redteamFile !== undefined) {
        const target = relative(ctx.cwd, isAbsolute(path) ? path : resolve(ctx.cwd, path));
        if (target !== redteamFile) {
          return { block: true, reason: `Blocked: red-team mode only writes ${redteamFile}.` };
        }
        return undefined;
      }
      if (researchId !== undefined) {
        const target = relative(ctx.cwd, isAbsolute(path) ? path : resolve(ctx.cwd, path));
        if (!new RegExp(`^specs/${researchId}-[a-z0-9][a-z0-9-]*/`).test(target)) {
          return { block: true, reason: `Blocked: research mode only writes inside specs/${researchId}-<slug>/.` };
        }
        return undefined;
      }
      if (PROTECTED_WRITE.test(path)) {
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

    const labels = {
      precommit: "make precommit",
      spec: "the spec format check",
      verify: "the full verification",
    };
    if (ctx.hasUI) ctx.ui.setStatus("factory", `factory: running ${labels[pending.gate.kind]}…`);
    const checked = await runGate(ctx.cwd, pending.gate, ctx.signal);
    if (ctx.hasUI) ctx.ui.setStatus("factory", undefined);

    if (checked.ok) {
      lastGreenState = pending.key;
      if (pending.gate.kind !== "verify") return undefined;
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
    const what = {
      precommit: "make precommit fails on your uncommitted changes",
      spec: "the spec does not have the required format",
      verify: "the full gate (guard from main + make check) fails on your branch",
    }[pending.gate.kind];
    return {
      entries: [
        ...event.entries,
        {
          type: "custom_message",
          customType: "factory-gate",
          content:
            `You are not done: ${what} (attempt ${String(gateRetries)}/${String(MAX_GATE_RETRIES)}). ` +
            `Fix the cause, never the gate:\n\n${tail(checked.output)}`,
          display: true,
        },
      ],
      continue: true,
    };
  });
}
