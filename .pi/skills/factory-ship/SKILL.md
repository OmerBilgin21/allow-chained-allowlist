---
name: factory-ship
description: How to take a task in this repo from a branch to "ready to land". Use whenever you change code or commit here.
---

# Shipping work in this repo

A branch is the PR. You work on `agent/<name>`, commit there, the harness verifies it, and the owner lands it on
`main`. `main` cannot move without the owner, and every commit passes a gate.

1. **Start**: `git switch -c agent/<name> main` (short kebab-case name). For a spec, the owner has already created
   `agent/<id>-<slug>` with the approved spec committed on it; work on that branch.
2. **Implement a spec**: change code until `go test -run TestCases .` passes. Never edit anything in `specs/` or
   `research/`; the guard rejects any difference from what the owner approved.
3. **Commit** with plain `git add` / `git commit` after each logical step. The first message line says what changed,
   the body says why. The pre-commit hook runs the guard (built from `main`), fmt, vet, lint and tests; a rejected
   commit prints exactly what to fix.
4. **Finish**: commit everything and stop. When you stop on a clean `agent/*` branch, the harness verifies it (guard
   from `main` plus `make check` in a fresh worktree). If it fails you are sent back with the output; fix, commit,
   stop again. When it passes, reply with the branch name and a short summary of what changed and why. You can run
   `make check` yourself earlier for faster feedback. You never land; the owner does.

## When the gate fails

- Read the failure. Guard and lint messages say what to do; do it.
- Fix the code, never the gate: no edits to protected paths (`AGENTS.md` lists them), no removed or changed test
  lines, no `t.Skip`, no lowered thresholds, no skipping hooks.
- If the task truly requires changing a protected file or an existing test, stop and explain why instead of working
  around it.

## Before stopping

If you leave uncommitted changes, the harness runs `make precommit` and sends you back to work while it fails (up to
5 times). Leave the tree committed or green.
