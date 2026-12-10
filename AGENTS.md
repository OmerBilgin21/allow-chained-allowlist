# AGENTS.md

This file provides guidance to AI agents when working in this repository.

## What this is

`allow-chained-allowlist` is a single-package Go CLI (`package main`) that decides whether an AI agent's tool call
should be allowed, asked about, or denied. Its main job is handling **chained / compound shell commands**
(`&&`, pipes, loops, `$(...)`, `bash -c`, redirects) by parsing them with `mvdan.cc/sh/v3/syntax` and checking every
individual call against a user allowlist, instead of matching the raw command string.

## Commands

```sh
make build        # go build -o allow-chained-allowlist .
make test         # all tests with -race, then fuzzes FuzzDecideInvariants for FUZZTIME (default 30s)
make lint         # golangci-lint run ./...
make fmt          # golangci-lint fmt (gofumpt + goimports)
make mutate       # gremlins mutation testing, fails below MUTATION_EFFICACY / MUTATION_COVERAGE (Makefile)
make coverage     # unit + binary statement coverage, fails below COVERAGE_MIN
make guard        # diff rules against GUARD_BASE (see "Factory rules")
make precommit    # fast gate before every commit: fmt, vet, lint, guard, tests
make check        # fmt, vet, build, lint, guard, test, coverage, mutate — the decisive gate
go test -run TestDecideBash/chain_allowed .   # single test / subtest
```

Lint config (`.golangci.yml`): 120-char line limit (`lll`), cyclop max complexity 20 (both relaxed in `_test.go`),
`nolintlint` requires a specific linter and an explanation.

Debugging the binary directly:

```sh
./allow-chained-allowlist --decide 'ls && make build' --cwd "$PWD"   # print verdict + reason
./allow-chained-allowlist --split  'cd x && echo hi > f'              # show parsed calls and write targets
./allow-chained-allowlist --dump-rules                                # show the parsed config
echo '{"kind":"bash","command":"ls"}' | ./allow-chained-allowlist --cwd "$PWD" --mode default
```

## Protocol

- Input on stdin: `{"kind":"bash|read|write|tool", "command"|"path"|"name": ...}`. Flags: `--cwd`, `--mode`
  (`default|plan|edit`), `--git-wrapper`.
- Output: exactly `{"verdict":"allow|ask|deny","reason":"..."}`, or **no bytes at all** when silent ("no opinion,
  the caller decides"). Any error (bad JSON, unknown kind, config failure) must also produce empty stdout and exit 0.
  Tests (`TestSilentProtocolEmitsNoBytes`, `TestProtocolOutputKeys`) enforce this.
- Config: `~/.config/agent-permissions/config.json` (created as `{}` if missing) with `directories`,
  `allow.{bash,tools}`, `deny.{bash,tools}`. Bash rules ending in ` *` or `:*` are prefix rules, otherwise exact.
  Tool patterns use `path.Match` globs. Non-existent `directories` are dropped.

## Architecture

Flow: `main.go` (flags) → `check.go` `RunCheck`/`DecideInput` (dispatch by kind) → `match.go` `Decide` /
`DecidePath` / `DecideTool`.

- `parse.go`: `ParseCommand` walks the shell AST into `Calls` (tokens, leading assignments, display text, `Dynamic`
  if the command name is not static) and `Writes` (output redirect targets, `Static` or computed). `sh|bash|zsh|dash -c
  '<script>'` is recursively parsed inline (max depth 4). `export/declare/local/readonly` become ordinary calls.
- `match.go`: `Decide` is the core policy. Precedence for bash:
  1. any call matching a deny rule → **deny** immediately
  2. `cd` followed by a read-only `git` subcommand (when `--git-wrapper` is set) → **deny** with suggested wrapper calls
     (`gitwrapper.go`)
  2b. `awk`/`gawk` (any path) whose first argument is not exactly `--sandbox` → **deny** with the corrected call
     (`awk.go`), even if awk is not allowlisted. gawk's sandbox blocks `system()`, in-program redirects/pipes,
     `getline` from commands and extensions; its file-writing options (`--dump-variables`, `--profile`,
     `--pretty-print`, `--debug`, `--load`) are in `forbiddenTokens`.
  3. dynamic command name or `eval`/`source`/`.` → **ask**
  4. a call not in the allowlist → **ask** if the command has multiple calls, **silent** if it is a single call
  5. write redirect outside allowed roots (cwd + config `directories`; `/dev/null` always ok; plan mode never
     auto-approves writes) → **ask**
  6. allowed command using a dangerous flag (`forbiddenTokens`: `find -exec`, `fd -x`, `rg --pre`, `git config
     --global`, write-by-flag like `sort -o` and `git diff --output`, …) → **ask**. `matchesForbiddenFlag` also
     matches `--flag=value`, abbreviated long flags (`--outp`, git and GNU tools accept unique prefixes) and short
     flags attached or grouped (`-o/x`, `-uo x`). `--` and a lone `-` never match.
  7. otherwise **allow**

  `NormalizeTokens` strips git global options (`-C`, `-c`, `--no-pager`, …) before matching. Inert builtins
  (`test`, `read`, `true`, …) are implicitly allowed.
- `gitwrapper.go`: `TrackDirectory`/`ResolveDirectory` follow `cd` through the chain. An unresolvable cd (`-`, globs,
  `$`) yields `""`, which forces relative writes to ask.
- `redirect.go`: path resolution (`~`, `~user`, relative), allowed-root checks, `CheckWrites`. Unknown `~user` paths
  are kept literal so they can never land inside an allowed root.
- `DecidePath`: reads inside roots → allow; writes inside roots → allow only in `edit` mode; everything else silent.

Reason strings are user/agent-facing and asserted verbatim in tests. Keep them stable or update the tests.
No comments in code are allowed.

## Tests

- `decide_test.go`: unit tests calling `Decide*` against an in-memory `ParseConfig` fixture.
- `integration_test.go`: runs the CLI as a subprocess with a fixture `HOME`, so the user's real config is never read.
  `TestMain` re-executes the test binary itself as the CLI (env `ALLOW_CHAINED_ALLOWLIST_RUN_MAIN`, passed only to
  `runTool` children), so the subprocess runs exactly the code under test, including gremlins' `-overlay` mutants.
  Do not go back to a separate `go build` there, or mutation testing silently stops seeing the integration tests.
  With `GOCOVERDIR` set it builds a separate `-cover` binary instead to collect binary coverage
  (`go tool covdata percent -i="$GOCOVERDIR"`).
- `userconfig_test.go`: `TestUserConfig*` deliberately reads the **real** `~/.config/agent-permissions/config.json`
  (read-only, `--decide` and stdin kinds only) and checks every rule, deterministic fuzzed chains/wrappers built from
  the allowlist (seed `fuzzSeed`), redirects into/outside the configured directories, and tool patterns, in all modes.
  It skips when the config is missing or a section is empty. `TestEmptyConfigIsGraceful` covers missing/empty configs
  with a fixture `HOME`.
- `invariants_test.go`: `TestForbiddenTokensFloor` and `FuzzDecideInvariants` are owned by the user. Never weaken,
  skip or edit them. If a task seems to require it, stop and ask the user. `FuzzDecideInvariants` checks properties
  that hold for any input: appending a denied command → deny, appending an unknown command or an outside write →
  never allow, plan mode never allows real writes, `bash -c` wrapping keeps a deny. Failing inputs land in `testdata/fuzz/` and are replayed by every later `go test`; commit them.
- `tables_test.go`: `TestInertBuiltinsCeiling`, `TestCodeRunnersFloor` and `TestShellInterpretersFloor` pin the
  security tables. They are owned by the user, same rules as `invariants_test.go`.
- `cases_test.go`: `TestCases` runs every row of `specs/*/cases.tsv` through the CLI against that directory's
  `config.json` (fixture `HOME` with `~/work` as cwd and `~/projects`). Owned by the user.
- `tools/guard`: the diff/coverage gate, tested with throwaway git repos.
- Security-relevant cases are named `TestBypass*`. Add one when fixing a bypass.
- Mutation testing: a LIVED mutant means no test notices that change. Kill it with a test that asserts the behaviour,
  never by computing the expectation with the function being mutated. The known equivalent survivors (no observable
  behaviour change) are `gitwrapper.go` slice capacity, the `> 0`/`>= 0` and `>`/`>=` boundaries in
  `NormalizeTokens`, `hasTokenPrefix`, `IsAllowedCommand`, the `~user` slash check in
  `ResolvePath` and the path sort comparator in `tools/guard` `changedFiles` (paths are unique). Anything else
  surviving is a test gap.

## Factory rules

Everything is local. The flow:

1. **Research** (owner + researcher agent, on `main`): `/research <idea>` in pi starts research mode. The researcher
   (role prompt `.pi/roles/research.md`) may only write inside `specs/<id>-<slug>/` and runs read-only bash. Each
   time it stops, the harness validates the spec format (`make specs`) and sends it back while invalid; once valid,
   it runs the reviewer (role prompt `.pi/roles/redteam.md`) as a read-only `pi -p` child on `reviewerModel` and
   sends any findings back to the researcher. At most `maxReviewRounds` rounds (hard limit); after the last one the
   researcher writes what is left to `specs/<id>-<slug>/open_questions_or_items.md`. Reports are kept in
   `.factory/redteam/<id>-<slug>-spec-round<N>.md` (gitignored). A new `/research …` from the owner starts a new
   set of rounds. The owner reviews, then leaves with `/research off`.
   `.pi/factory.json` (owner only) sets `implementerModel` (used in sessions on `agent/*` branches),
   `reviewerModel` (the automatic reviewer and `/redteam`) and `maxReviewRounds`.
2. **Approve** (owner, on `main`): `make approve` finds the one drafted spec under `specs/` (`NAME=` picks one if
   there are several), validates it, creates `agent/<id>-<slug>`, commits the spec with the owner flag (spec-only
   commits skip the tests, the cases are not implemented yet) and points `refs/factory/specs/agent/<id>-<slug>` at
   it. On an `agent/*` branch, `make approve` re-approves a revised spec at HEAD.
3. **Implement** (implementer agent, skill `factory-ship`, on that branch): commits pass the pre-commit hook; when it
   stops on a clean branch, the harness runs `scripts/verify` (taken from `main`): the guard and `make check` in a
   temporary worktree, and sends it back while that fails. A finished session means a verified branch.
   **Implementation review** (owner, optional, manual): on the branch, in a fresh pi session, `/redteam` switches
   to the reviewer model and attacks the spec and the implementation (`.factory/redteam/<id>-<slug>-implementation.md`). Findings marked `implementation`
   go to the implementer; findings marked `spec` go to `/research …` on the branch (it revises the branch's spec),
   followed by `make approve` there and the implementer again.
4. **Land** (owner, on `main`): `make land BRANCH=...` runs no checks. It fast-forwards `main` (a branch verified
   against an older `main` must be rebased and is then verified again), then deletes the branch and its approval ref.

`make verify BRANCH=...` runs the verification by hand. The gates always use the guard and scripts **from `main`**,
so changing them on a branch never changes what judges it.

- **Git hooks** (installed by the owner with `make hooks`, from `main`): `pre-commit` rejects commits on `main` and
  runs the guard plus `make hook-checks` (fmt-check, vet, lint, spec format, tests); `reference-transaction` rejects
  any update of `main` or `refs/factory/*` unless the owner sets `FACTORY_OWNER=1`.
- **Specs** live in `specs/<id>-<slug>/` with exactly `spec.md` (sections Intent, Background, Research, Behaviour,
  Risks, Open questions), `config.json`, `cases.tsv`, optional `research/` and optional
  `open_questions_or_items.md`; `tools/guard` `spec` enforces the
  format, `.pi/roles/research.md` documents it. Specs only reach `main` together with their implementation.
  On a branch with an approval ref, the guard accepts `specs/` content only if it is identical to the approved ref.
- **Implementing a spec** means changing the code until its cases pass (`go test -run TestCases .`) and
  `make check` passes. Never edit the spec; if it looks wrong, stop and say why.
- **Protected paths** (owner only): `invariants_test.go`, `tables_test.go`, `cases_test.go`, `specs/` and
  `research/` (except the approved spec of the branch), `tools/guard/`, `lint/`, `scripts/`, `.golangci.yml`,
  `Makefile`, `.github/`, `AGENTS.md`, `.pi/`.
- **Tests only grow**: no existing `_test.go` line may change or disappear, no new `t.Skip`. Fuzz corpus entries in
  `testdata/fuzz/` may only be added.
- **Never commit** `.claude/` directories, or `.pi/` directories below the root. The root `.pi/` is the pi factory
  harness (`.pi/extensions/factory.ts`, skill `factory-ship`, role prompts `.pi/roles/` that only `/research` and
  `/redteam` load, so their modes are always on), loaded automatically by pi in this repo. It blocks hook bypasses
  (`--no-verify`, `hooksPath`, `.git/`, `FACTORY_OWNER`, `OVERRIDE`), `make approve/land`, `git config`, `git push`,
  `gh` and edits to the harness files. On `agent/*` branches it sends the agent back to work while uncommitted
  changes fail `make precommit` or the committed branch fails verification; red-team sessions are never gated.
- `lint/rules.go` (ruleguard, run by `make lint`) enforces: only `main.go` exits, only `main.go`/`check.go` write
  stdout, only `match.go` produces allow verdicts, no `panic`.
- Owner overrides: `FACTORY_OWNER=1 git commit ...` (protected paths and test edits on a commit, commits on `main`)
  and `make verify BRANCH=... OVERRIDE=1` (verifying a branch that changes protected paths or existing tests, then
  `make land`).

## Acceptance criteria for tasks:
- The project must build via make build
- Project must be formatted via make fmt.
- Project must be linted via make lint.
- Project must be tidied via make tidy.
- There should be no linting errors/warnings introduced unless user deliberately allows it, and in that case either an explicit exclusion should be written for that instance or that rule must be excluded as a whole. No lingering lint errors/warnings.
- Tests must pass, if you've changed the existing tests, you must justify your change. New addition of tests of course do not require justification.
- New tests must test a meaningful piece of code. Code not written in this project (e.g. library code or external packages must not be tested)
- `make check` must pass. It runs lint, guard, `make test` (all tests with the race flag on, plus fuzzing),
  `make coverage` (≥ 90%, enforced) and `make mutate`.
