# 000 Baseline behaviour

## Intent

Pin the behaviour the engine had when the factory was introduced, so later specs cannot silently change it.

## Background

The engine (`match.go` `Decide`) denies on deny rules, denies unsandboxed awk with a corrected call, asks for dynamic
commands, eval and source, asks for unknown calls inside chains and stays silent for a single unknown call, asks for
writes outside the allowed directories (and for every real write in plan mode), and asks for dangerous flags from
`forbiddenTokens`.

## Research

None, this spec records existing behaviour.

## Behaviour

No change. The cases pin one example per precedence step in all modes.

## Risks

None.

## Open questions

None.
