---
name: factory-ship
description: How to take a task in this repo from a branch to "ready to land". Use whenever you change code or commit here.
---

# Shipping work in this repo

A branch is the PR. You work on `agent/<name>`, commit there, and the owner lands it on `main` with `make land`.
`main` cannot move without the owner, and every commit passes a gate.

1. **Start**: `git switch -c agent/<name> main` (short kebab-case name; for a spec, its directory name).
2. **Implement a spec**: copy `specs/<id>/config.json` and `specs/<id>/cases.tsv` unchanged into `cases/<id>/`, then
   change code until `go test -run TestCases .` passes. Never edit the copied cases.
3. **Commit** with plain `git add` / `git commit` after each logical step. The first message line says what changed,
   the body says why. The pre-commit hook runs the guard (built from `main`), fmt, vet, lint and tests; a rejected
   commit prints exactly what to fix.
4. **Finish**: run `make check` (the full gate `make land` will run). When it passes and the tree is clean, reply
   with the branch name, a short summary of what changed and why, and the line `ready to land: make land
   BRANCH=agent/<name>`.

## When the gate fails

- Read the failure. Guard and lint messages say what to do; do it.
- Fix the code, never the gate: no edits to protected paths (`AGENTS.md` lists them), no removed or changed test
  lines, no `t.Skip`, no lowered thresholds, no skipping hooks.
- If the task truly requires changing a protected file or an existing test, stop and explain why instead of working
  around it.

## Before stopping

If you leave uncommitted changes, the harness runs `make precommit` and sends you back to work while it fails (up to
5 times). Leave the tree committed or green.
