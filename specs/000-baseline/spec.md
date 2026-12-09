# 000 baseline

Status: active

## Intent

Pin the behaviour the engine had when the factory was introduced, and document the spec format.

## Format

A spec is a directory `specs/<id>-<slug>/` with:

- `spec.md`: intent, research (flag classifications with quoted help lines), predicted verdict changes, risks.
- `config.json`: the permission config the cases run against (same schema as the user config).
- `cases.tsv`: one case per line, tab separated: `command  mode  verdict  reason-substring  spec-id`.
  - mode: `default`, `plan`, `edit` or `all`
  - verdict: `allow`, `ask`, `deny` or `silent`
  - reason-substring: text the reason must contain, `-` for none
  - lines starting with `#` are ignored

A spec is activated by an implementation PR copying `config.json` and `cases.tsv` unchanged to `cases/<id>-<slug>/`.
`TestCases` runs every active case through the CLI. The guard rejects any copy that differs from the approved spec.
