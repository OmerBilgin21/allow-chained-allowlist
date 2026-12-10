# 001 Static variable resolution

## Intent

Let chains like `T=/tmp/pi-clipboard-77568906.png; cat "$T"` be auto-approved
by tracking variables assigned within the same command chain, under one rule:
**each variable gets one plain assignment.** A name used as `"$NAME"` either
never is written in the chain (ambient — opaque exactly as today), or is set
exactly once by a plain `NAME=value` statement; its quoted expansions are then
substituted and the call is checked as if the value had been typed. **Any other
way of writing a name the chain also uses is denied with the corrected form** —
second assignments, `+=`, arrays, loop variables used after their loop,
namerefs, `read`-from-here-string, `printf -v`, `export U=…` followed by a use
of `U`, `${U:=…}`, and friends — so the agent is
redirected to the one form that can be checked instead of being prompted about
an unverifiable one. Unquoted expansions of known values are denied with a
quoting hint (the shell may split them on an IFS the engine cannot see). Values
from `$(...)`/`$((...))` still ask: there is no rewrite to suggest. Redirect
targets through variables stay out of scope and keep asking. This closes the
existing holes where dangerous flags, denied commands or denied paths hide
inside a variable (`T=-o; sort "$T" f`, `T=/etc/shadow; for f in "$T"; do cat
"$f"; done`, `printf -v U %s -o; sort "$U" x` are allowed today) while making
the common agent pattern "assign a path once, reuse it" safe and quiet. Common
loop shapes (`for f in *.go; do wc -l "$f"; done`, `files=$(ls); for f in
$files; do …; done`, `cmd | while read -r f; do …; done`) keep today's verdicts;
existing tests pin them.

## Background

Standalone assignments are dropped entirely: `parse.go` `parseScript` skips
`*syntax.CallExpr` nodes with zero `Args`, so `T=value` (including `T+=`,
`T=(...)`) produces no `Call`. `wordValue` marks any word containing a
`*syntax.ParameterExp` non-static, so `$T` tokens keep their literal printed
form and are matched as opaque text. `match.go` `scanCalls.classify` checks deny
rules, the awk sandbox check, `codeRunners`, dynamic command names, the
allowlist and `forbiddenTokens` all on literal tokens; `redirect.go`
`CheckWrites` never allows a non-static redirect target.

Nothing in the engine knows about shell scopes or variable lifetimes:
`(T=x)` and `{ T=x; }` are treated the same, `declare -n R=T` aliases `T`
without a trace, `for f in -o; do :; done; sort "$f" x` keeps `-o` in `f`
afterwards, and `printf -v U %s -o` sets `U` behind the engine's back.

Measured verdicts today (see `research/current-verdicts.txt`; verdicts that
depend on the allowlist are noted):

- `T=/tmp/x.png; cat "$T"` -> allow (assignment dropped, `cat *` matches opaque `"$T"`)
- `T=-o; sort "$T" f` -> **allow** (forbidden flag hidden in a variable)
- `T=-o; sort "$T" f | cat` -> **allow** (uses in pipeline segments are opaque too)
- `T=/etc/shadow; (cat "$T")`, `T=/etc/shadow; ls $(cat "$T")` -> **allow**
- `T=/etc/shadow; for f in "$T"; do cat "$f"; done` -> **allow** (iterator laundering)
- `for f in -o; do :; done; sort "$f" x` -> **allow** (`f` survives the loop)
- `T=x; declare -n R=T; R=-o; sort "$T" f` -> ask only because `declare` is
  unlisted; the aliasing itself is invisible
- `printf -v U %s -o; sort "$U" x` -> ask only because `printf` is unlisted
- `T=-o; bash -c 'T=x'; sort "$T" f` -> **allow** (the inner assignment is
  invisible; `bash -c` does not even see non-exported parent variables)
- `T=rm; $T -rf /` -> ask, `the command name is only known at runtime`
- `IFS=X; W="catX/etc/shadow"; $W` -> ask today (dynamic)
- `T=$(python x.py); ls "$T"` -> deny (the inner command substitution is walked)
- `cat "$HOME/.ssh/id_rsa"` -> allow (env vars opaque, `cat *` matches)

## Research

External semantics come from `man bash` (quoted in full in
`research/bash-man-assignments.txt`):

- **The engine judges as bash, not POSIX sh — an explicit assumption of this
  spec.** Prefix assignments "are added to the environment of the executed
  command and do not affect the current shell environment" (bash; a POSIX
  special builtin would keep them), `bash -c` starts a new process that sees
  only exported variables, and `+=`, arrays and `declare -n` are bash
  features. Under a POSIX shell some verdicts would differ; that is out of
  scope. Source: man bash, SIMPLE COMMAND EXPANSION / COMMAND EXECUTION
  ENVIRONMENT.
- Scoping: `(list)` is executed in a subshell and "variable assignments ... do
  not remain in effect"; `{ list; }` "is executed in the current shell
  environment"; pipeline elements and command substitution run "in a subshell".
  A subshell inherits the shell's variables (exported or not), so **uses**
  inside `( )`, `$( )` and pipelines resolve against the parent table;
  assignments made there never affect the parent. `bash -c` is different: a
  new process that does not see non-exported variables, so it gets its own
  table, seeded only from prefix assignments. Source: man bash.
- Word splitting: unquoted expansions are "subject to further word splitting
  and pathname expansion", quoted expansions are "a single word"; the splitter
  is IFS, which the engine cannot observe (chain-set `IFS=X`, ambient, or
  default — any IFS character can split a value with no whitespace at all).
  The only enforceable rule: never substitute an unquoted expansion.
  Source: man bash, PARAMETERS.
- Prefix assignments seed the command's environment: "the variable assignments
  are part of that command's environment for as long as it executes" — this is
  what makes `T=x bash -c 'cat "$T"'` dangerous and requires seeding the
  inlined script's table. Source: man bash.

Parser facts relied on (mvdan.cc/sh/v3, see `parse.go`): a word's `Parts`
distinguish `*syntax.Lit` / `*syntax.SglQuoted` / `*syntax.DblQuoted` (static)
from `*syntax.ParameterExp` (`$T`, `${T}`), `*syntax.CmdSubst` (`$(...)`) and
`*syntax.ArithmExp` (`$((...))`); quote context is visible, so quoted and
unquoted expansions are distinguishable. A tilde word (`~/x`) is static literal
text; `~` expansion happens later in `redirect.go` `ResolvePath`. Assignment
forms are visible on the AST (`+=` carries a different token, arrays carry
subscripts); `$'...'` values are not decoded by the engine, so their raw text
would differ from the bytes the shell stores. `[[ ]]` is not a `CallExpr`;
`if`/`case` bodies and loop bodies are walked.

## Behaviour

### The one rule

A name used in the chain is in exactly one of three states:

1. **Ambient** — never written in the chain. Opaque exactly as today: no
   substitution, no ask, no deny (`cat "$HOME/x"` stays allow).
2. **Plain** — written exactly once by a plain `NAME=word` statement (single
   `=`, no `+=`, no array), before its first use. Quoted expansions of it are
   substituted and the call is checked as if the value had been typed.
3. **Written any other way** — the write is a deny form (below), with the
   corrected call in the reason.

Uses are checked everywhere a command is checked: arguments and command names
of every call, **including uses inside pipeline segments, `( )` bodies and
`$( )` substitutions**, which resolve against the single parent table (a
subshell sees the shell's variables). `bash -c` scripts are the exception: a
new process, own table (see below). Control-flow words, `[[ ]]` conditions and
`case` patterns are not command contexts and carry no verdict on their own, but
the bodies of `if`/`for`/`while`/`until`/`case` are command contexts and are
checked normally.

### Recording plain assignments

Recorded wherever they appear as elements of a command list: top-level
statements, `&&`/`||` chain elements (`cd /tmp && T=x && cat "$T"` works), and
the top-level statements of an inlined `bash -c` script. A conditional
assignment that does not run leaves the name at its previous value (ambient or
its earlier plain one) — sound, because the agent cannot choose an ambient
value from inside the chain.

Value classes:

- Static word (literals/quotes only, `~` kept literal) -> known.
- References to other **known** plain names through plain `$NAME`/`${NAME}`
  forms -> resolved transitively -> known.
- Contains `$'...'` -> unknown (the engine records raw text; the shell stores
  decoded bytes): `T=$'\x2do'` is `-o`.
- Contains `$(...)`, `$((...))`, or references another plain name that is
  itself unknown -> unknown (hard-ask class).
- Built only from literals and references to **ambient** names, with no
  command substitution, arithmetic or operator expansion (`T=$HOME/x`,
  `T=$UNSET`) -> ambient-sourced (deny-with-alternative class, below).

A bare assignment statement is inert: it needs no allowlist entry and does not
count towards the multi-call unmatched rule (`T=x; sleep 1` stays silent).

### Writes that are denied, with the corrected form

These deny forms sit next to the awk deny: they fire even for calls that are
not allowlisted, and the reason carries the corrected call.

| write form | verdict | reason contains | corrected form suggests |
|---|---|---|---|
| second plain assignment to a used name (`T=a; T=b`) | deny | "new name" | use a new name for the new value |
| `+=`, array `T=(...)`, indexed `T[i]=...` (`T=/etc/sha; T+=dow`) | deny | "full value" | write the full value in one plain assignment |
| assignment inside a loop/if/case/function body to a name that is also assigned or used outside that body, or used in that body before the assignment (`T=x; for ...; do cat "$T"; T=y; done`) | deny | "before the" | assign it before the loop, or before its first use in the body |
| use of a `for`/`select` loop variable **after** its loop (`for f in -o; do :; done; sort "$f" x`) | deny | "use the value directly" | use the value directly, or assign it plainly |
| a `for`/`select` list word that expands a **known** plain name (`for f in "$T"`, `for f in $files` with `files="a b"`) | deny | "loop list" | write the values directly into the loop list |
| a static `for`/`select` list word starting with `-` (`for f in -o`) | deny | "pass the flag directly" | pass the flag directly to the command |
| nameref (`declare -n R=T`, `local -n`, `readonly -n`) when a involved name is used | deny | "alias" | use `$T` directly |
| assignment inside an inlined `bash -c` script to a name also written/used outside (`T=-o; bash -c 'T=x'; sort "$T" f`) | deny | "different name" | use a different name in the inner script |
| `read NAME` from a here-string/heredoc (`read U <<< -o`, `while read -r f; ... done <<< -o`) | deny | "assign it as" | assign it as a plain assignment |
| `mapfile`/`readarray`, `printf -v NAME`, `getopts SPEC NAME`, `let`, `declare`/`local`/`readonly`/`export NAME=value`, `${NAME:=v}`/`${NAME=v}`/`${NAME?=v}` | deny | "assign it as" | assign it as a plain assignment |
| `unset NAME` on a used name | deny | "removes" | the name may only be set once, plainly |

The writer rows (`read` from a here-string, `mapfile`, `printf -v`, `getopts`,
`let`, `declare`/`local`/`readonly`/`export NAME=value`, `unset`) are deny forms
only when the chain **uses** the name after the write; inside a loop, any use
in the same loop counts as after. A write to a name the chain does not use
afterwards is an ordinary call, checked as today
(`export PATH=/tmp/evil:$PATH && git status` keeps asking "not in the
allowlist" when `export` is unlisted).

The invariant is "one plain assignment per used name; every other write is a
deny form". The table is the detection surface for the forms that exist today;
an exotic or future writer the engine does not recognize leaves the name
ambient (the documented residual below), so the rule stays honest without
naming every builtin.

**Loop variables are opaque inside their own body, denied after it.** Inside
the body of `for f in ...` / `select f in ...`, `f` behaves exactly as today:
opaque, no substitution, no ask, no deny. `for f in *.go; do wc -l "$f"; done`
allows, `for f in a b; do rm "$f"; done` stays a single unmatched call (silent)
with the reason `not in the allowlist: rm "$f"`. Three shapes are denied with a
corrected form:

- a use of `f` **after** the loop (`f` keeps its last value): "use the value
  directly";
- a list word that expands a **known** plain name (`for f in "$T"`): "write the
  values directly into the loop list" — the laundering path from a checked
  value into an opaque one;
- a static list word starting with `-` (`for f in -o`): "pass the flag
  directly".

List words with **unknown** plain names (`files=$(ls); for f in $files`) are
not uses in the ask sense: word splitting is the point of a loop list, the
values come from a command that is checked on its own, and `f` stays opaque.
List words with **ambient-sourced** plain names follow the normal
"reference them directly" deny. A plain assignment to `f` inside its own body
is a second write ("new name").

**Assignments inside a loop body** are plain assignments like any other when
the name is assigned only there, used only in that body, and every use comes
after the assignment in the body
(`for f in a b; do d=/tmp; ls "$d"; done` allows). Otherwise they are the
"before the" deny form above.

**The `while read` carve-out** (the one writer form agents really need):
`while read -r f; do ...; done < file` and `cmd | while read -r f; do ...;
done` leave `f` ambient/opaque — the data comes from a file or from another
command, which is checked on its own. The same `read` with a here-string or
heredoc source is a deny form: that form exists to smuggle a literal value in.

**Child shells — assignments ignored, uses resolved.** Assignments inside
`( )`, `$( )`, pipeline segments and background `&` jobs are not recorded and
not denied: they cannot affect the parent. **Uses** there resolve against the
parent table: `T=-o; sort "$T" f | cat` asks (forbidden flag),
`T=/etc/shadow; (cat "$T")` and `T=/etc/shadow; ls $(cat "$T")` deny.

**`bash -c` and nested scripts.** The inlined script gets its own table,
seeded only from the call's prefix assignments (static -> known, otherwise ->
unknown), because `bash -c` does not see non-exported parent variables:
`T=/etc/shadow bash -c 'cat "$T"'` denies. Prefix assignments do not persist
into the outer chain. An inner assignment to a name the outer chain also
writes or uses is a deny form ("different name"); otherwise inner plain
assignments record in the inner table (`bash -c 'T=/tmp/x; cat "$T"'` allows).

### Use rules (per token, in chain order)

- Quoted expansion of a **known** plain name (`"$T"`, `"${T}.png"`, `pre"$T"`)
  -> substitute the resolved value; deny rules, allowlist, `forbiddenTokens`,
  the awk sandbox check and `codeRunners` all see it. A quoted command name
  that resolves is no longer "dynamic" (`"$T" -rf /` with `T=rm` denies).
- **Unquoted** expansion of a known plain name -> **deny**, reason contains
  "not quoted" plus the corrected call with the expansion quoted (the awk-deny
  shape): the shell may split or glob it on any IFS, including an ambient one.
- Use of an **ambient-sourced** plain name -> **deny**, reason contains
  "reference them directly" plus the corrected call with the underlying
  ambient references inlined (`T=$HOME/x; cat "$T"` suggests `cat "$HOME/x"`,
  which the engine tolerates inline).
- Use of any other **unknown** plain name (`$(...)`, `$((...))`, `$'...'`,
  transitively unknown) -> **ask**, reason contains "only known at runtime".
  There is no canonical rewrite to suggest — inlining would only launder the
  ask into today's opaque-allow inline form — so the user decides. This sits
  at the dynamic-command tier: after deny rules and the deny forms, before the
  unmatched-call rule.
- Operator or indexed expansion of a plain name that is not an assignment
  operator (`${T#X}`, `${T:-x}`, `${T[0]}`, `${!T}`) -> **ask**, reason
  contains "cannot be computed" (the spec does not compute shell operator
  semantics). Ambient names stay opaque.
- Redirect targets through variables keep asking ("computed at runtime"), even
  when the name is known (reads-only scope, owner decision).

### Precedence

Deny rules and the awk sandbox check run on substituted tokens; the write-form
denies and the unquoted deny sit next to the awk deny (before the
allowlist/unmatched logic); the ambient-sourced deny and the unknown-use ask
sit at the dynamic-command tier; the unmatched rule is unaffected (plain
assignments are not calls); writes and forbidden tokens run on substituted
tokens.

### Before -> after, per shape (mode-independent unless noted)

- `T=/tmp/x.png; cat "$T"`: allow (opaque) -> allow (resolved, still matched)
- `T=-o; sort "$T" f`: allow -> **ask** (`-o` resolved, forbidden token)
- `T=-o; sort "$T" f | cat`: allow -> **ask** (pipeline use resolves)
- `T=/etc/shadow; (cat "$T")`: allow -> **deny** (child-shell use resolves)
- `T=/etc/shadow; ls $(cat "$T")`: allow -> **deny**
- `S=/etc/shadow; cat "$S"`: allow -> **deny** (deny rule on resolved value)
- `T=rm; "$T" -rf /`: ask (dynamic) -> **deny**; `T=ls; "$T" -la`: allow
- `T=eval; "$T" ls`: ask (dynamic) -> ask (code runner, new reason)
- `T=--sandbox; awk "$T" '{print}' f`: deny -> **allow**; `T=-f; ...` stays deny
- `T=a; T=b; cat "$T"`: allow -> **deny** "new name"
- `T=/etc/sha; T+=dow; cat "$T"`: allow -> **deny** "full value"
- `T=x; T=(/etc/shadow); cat "$T"`: allow -> **deny** "full value"
- `T=x; for i in 1 2; do cat "$T"; T=/etc/shadow; done`: allow -> **deny**
  "before the"
- `T=/etc/shadow; for f in "$T"; do cat "$f"; done`: allow -> **deny** "loop
  list"
- `for f in -o; do sort "$f" x; done`: allow -> **deny** "pass the flag
  directly"
- `for f in -o; do :; done; sort "$f" x`: allow -> **deny** "use the value
  directly"
- `for f in *.go; do wc -l "$f"; done`, `for f in a b; do cat "$f"; done`,
  `files=$(ls); for f in $files; do grep -n foo "$f"; done`: allow -> allow
  (loop variable opaque inside its body)
- `for f in a b; do rm "$f"; done` (rm unlisted, not denied): silent -> silent
- `printf "%s\n" a | while read -r f; do cat "$f"; done`: allow -> allow
  (carve-out); `while read -r f; ... done <<< -o`: allow -> **deny** "assign
  it as"
- `printf -v U %s -o; sort "$U" x`: allow -> **deny** "assign it as"
- `T=x; declare -n R=T; R=-o; sort "$T" f`: ask (unlisted declare) -> **deny**
  "alias"
- `T=-o; bash -c 'T=x'; sort "$T" f`: allow -> **deny** "different name"
- `T=/etc/shadow bash -c 'cat "$T"'`: allow -> **deny** (seeded table)
- `T=$HOME/x; cat "$T"`: allow -> **deny** "reference them directly"
- `T=$(ls); cat "$T"`: allow -> **ask** "only known at runtime"
- `T=ls; $T -la`: ask (dynamic) -> **deny** "not quoted"
- `IFS=X; T="inX-oXout"; sort $T`: allow -> **deny** "not quoted"
- `cat "$HOME/.ssh/id_rsa"`: allow -> allow (ambient, unchanged)
- `T=x` alone: allow -> allow; `T=x; sleep 1`: silent -> silent
- `cmd > "$T"` with known `T`: ask -> ask (unchanged)

### Compatibility with existing tests

Existing tests are frozen and keep their verdicts and reasons; this spec must
not contradict them. The ones touching this feature, pinned again as case rows
(with `grep *` and `wc *` in this spec's config, and `chmod` standing in for
the fixture's unlisted `rm`, because this config denies `rm *`):

- `decide_test.go:60`, `integration_test.go:282`:
  `files=$(ls); for f in $files; do grep -n foo "$f"; done` -> allow
- `decide_test.go:61`, `integration_test.go:283`:
  `for f in *.go; do wc -l "$f"; done` -> allow
- `decide_test.go:62`, `integration_test.go:284`:
  `ls | while read -r f; do cat "$f"; done` -> allow
- `decide_test.go:65`, `integration_test.go:357`:
  `for f in a b; do rm "$f"; done` -> silent
- `decide_test.go:115`: `ls; for f in a; do rm "$f"; done` -> ask, reason
  exactly `not in the allowlist: rm "$f"` (the loop variable is not substituted
  into the display)
- `integration_test.go:348`: `export PATH=/tmp/evil:$PATH && git status` ->
  ask "not in the allowlist:" (a write without a later use is an ordinary call)

## Risks

Bypass attempts considered and how the cases cover them:

- Hidden dangerous flags / denied paths / denied commands through a plain
  variable (`T=-o; sort "$T" f`, `S=/etc/shadow; cat "$S"`, `T=rm; "$T" -rf
  /`, brace form `"${S}"`): substitution before deny/forbidden checks.
- Uses hidden in child shells (`sort "$T" f | cat`, `(cat "$T")`,
  `$(cat "$T")`): child-shell uses resolve against the parent table.
- Iterator laundering: a known value fed into a loop list (`for f in "$T"`)
  denies "loop list"; a literal flag in a loop list (`for f in -o`) denies
  "pass the flag directly"; a loop variable used after its loop denies "use
  the value directly". Inside its body the loop variable is opaque, as today.
- Command names through a loop variable (`for c in rm; do "$c" -rf /; done`):
  the opaque name is dynamic and asks, as today.
- Nameref aliasing (`declare -n R=T; R=-o`): deny form "alias".
- Value smuggling through writers (`printf -v U %s -o`, `declare U=-o`,
  `export U=-o`, `read U <<< -o`, `${U:=-o}`, `while read ... <<< -o`): deny
  forms "assign it as"; the agent is redirected to the plain form, which is
  then checked honestly.
- `+=`/array rebinding (`T+=dow`, `T=(...)`): deny forms "full value"; no
  stale base value can exist because there is no rebinding.
- Rebinding to downgrade (`T=a; T=b`, `T=a; T=$(ls)`): deny form "new name".
- Loop-body reassignment (iteration-2 staleness): deny form "before the"; no
  pre-scan needed.
- Conditional assignments (`false && T=x`, `true || T=a`): recorded if they
  run; if not, the name keeps its previous value — the agent cannot choose an
  ambient value from inside the chain, so no stale-known allow exists.
- Subshell/background assignments (`(T=x)`, `T=a &`, `$(T=a)`, `T=x | cat`):
  ignored, sound because they cannot affect the parent.
- `bash -c` table sharing (`T=-o; bash -c 'T=x'; sort "$T" f`): own table plus
  the "different name" deny form.
- IFS smuggling and ambient-IFS splitting (`IFS=X; T="inX-oXout"; sort $T`,
  `IFS=X; W="catX/etc/shadow"; $W`): every unquoted expansion of a known name
  denies "not quoted" with the quoted corrected call.
- Unknown values (`T=$(ls)`, `T=$((1+1))`, `$'...'`, transitive unknowns):
  hard ask on use; denied inner commands still deny (`T=$(python x.py)`).
- Operator/indirect expansions (`${T#X}`, `${!T}`, `${T[0]}`): ask "cannot be
  computed", fail closed.
- Multi-assignment statements (`A=1 B=/etc/shadow`): every name records
  plainly; a denied value denies.
- Wrapping in `bash -c`: inner plain assignments record in the inner table;
  `bash -c 'T=/etc/shadow; cat "$T"'` still denies.
- Assignment smuggling (`T=x; sleep 1`): plain assignments stay inert, so the
  silent protocol for single unlisted calls is preserved.
- Resolved `cd` feeding directory tracking (`T=/tmp; cd "$T" && ls > rel.txt`):
  allow inside a root, ask outside with `T=/etc`.

Residual risks accepted:

- Ambient env vars stay opaque (`sort "$SOME_ENV_VAR"` still allowed): today's
  behaviour, unchanged; the owner chose not to resolve env vars.
- Literal non-flag loop lists stay opaque inside the body
  (`for f in /etc/shadow x; do cat "$f"; done` allows): path deny rules are
  matched on the written text, and a set-based check is out of scope. Flags in
  loop lists are denied, so `forbiddenTokens` cannot be bypassed this way.
- Writes to environment-affecting names without a later use
  (`export PATH=/tmp/evil:$PATH && git status`) stay ordinary calls, as today;
  poisoned-environment chains are out of scope for this spec.
- Values from command substitution still ask on use, including inside loop
  bodies (`for f in *.go; do n=$(wc -l < "$f"); echo "$n"; done` asks at the
  `echo`).
- Exotic or future writers the engine does not recognize (`wait -p`, `coproc`,
  whatever bash adds next) leave the name ambient. The invariant ("one plain
  assignment per used name") is stated so new forms join the deny family, but
  detection requires the engine to know the form.
- `read -r f` from stdin (no file/pipe/here-string source) stays ambient/opaque
  (today's behaviour); the agent cannot choose stdin content from inside the
  chain.
- Inline forms are opaque-allowed today (`cat "$(ls)"`, `cat "$HOME/x"`,
  `cat /etc/sh*`): the ambient-sourced deny redirects to the direct form, which
  is exactly this residual — tightening inline substitutions is out of scope.
- Function bodies: calls inside them are checked; an assignment there is a body
  write deny form, but a function *call* is checked as one call, which only
  matters if the function name itself is allowlisted.
- Substitution compares resolved strings, so a quoted multi-word value becomes
  one token (which is what the shell does); deny is checked first.

False positives guarded by cases: ambient env reads (`cat "$HOME/..."`,
`cat "$NOPE"`), single static assignments, empty quoted values (`T=; cat
"$T"`), `T=$(ls)` when the value is unused, chains of inert assignment plus one
allowed call, quoted glob values (`ls "$T"` with `T="f*"`), brace form,
tilde-carrying transitive values, quoted command names, `cd` through a known
variable (including its effect on relative writes), `cd /tmp && T=x && cat
"$T"` (conditional chain assignment), `export U` without a value (ambient,
allowed), pipe/file `while read` loops (opaque, allowed), glob, literal and
command-substitution `for` loops (opaque loop variable, allowed), body-local
plain assignments, writes without a later use (ordinary calls), and the
redirect cases which must keep asking in all three modes.

## Open questions

None.