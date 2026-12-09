---
name: factory-ship
description: How to take a task in this repo from branch to PR with the factory tools (factory_branch, factory_commit, factory_pr). Use whenever you change code, commit, push or open a PR here.
---

# Shipping work in this repo

Bare `git commit/push/add/switch/...` and `gh` are blocked here. The factory tools are the only way to ship, and each
one runs the gate itself, so a commit or PR exists only if the gate passed.

1. **Start**: on `main`, call `factory_branch` with a short kebab-case name (`agent/<name>` is created from
   `origin/main`). For a spec, use the spec directory name, e.g. `001-sort-output`.
2. **Implement a spec**: copy `specs/<id>/config.json` and `specs/<id>/cases.tsv` unchanged into `cases/<id>/`, then
   change code until `go test -run TestCases .` passes. Never edit the copied cases.
3. **Commit** with `factory_commit` after each logical step: exact `paths`, and a message whose first line says what
   changed and whose body says why. It runs `make precommit`; on failure, nothing is committed.
4. **Finish** with `factory_pr`: title plus a body covering what changed, why, which spec it implements, and anything
   the reviewer should look at. It runs the full `make check`, pushes and opens or updates the PR. The task is done
   only when `factory_pr` succeeds. Only the owner merges.

## When the gate fails

- Read the failure. Lint and guard messages say what to do; do it.
- Fix the code, never the gate: no edits to protected paths (`AGENTS.md` lists them), no removed or changed test
  lines, no `t.Skip`, no lowered thresholds.
- If the task truly requires changing a protected file or an existing test, stop and explain why to the user
  instead of working around it.

## Before stopping

If you leave uncommitted changes, the harness runs `make precommit` and sends you back to work while it fails (up to
5 times). Leave the tree either committed or green.
