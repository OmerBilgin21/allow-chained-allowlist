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

`TestCases` runs every spec's cases through the CLI. A spec only exists on `main` together with its implementation:
the owner commits it on the branch `agent/<id>-<slug>` and approves it with `make approve`, which points
`refs/factory/specs/<branch>` at that commit. The guard rejects any spec content on the branch that differs from the
approved ref, and any change to a spec that is already on `main`.
