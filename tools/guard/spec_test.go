package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validSpecDoc = `# 001 Sort output flag
## Intent
Ask for sort -o.
## Background
sort is allowlisted.
## Research
sort --help: -o, --output=FILE write result to FILE.
## Behaviour
sort -o x ask in all modes.
## Risks
None.
## Open questions
None.
`

const validCases = "# command\tmode\tverdict\treason\tspec\nsort -o x f\tall\task\tcan execute\t001\nsort f\tdefault\tallow\t-\t001\n"

func writeSpec(t *testing.T, name string, files map[string]string) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), name)
	for file, content := range files {
		writeFile(t, dir, file, content)
	}
	if len(files) == 0 {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

func validSpecFiles() map[string]string {
	return map[string]string{
		"spec.md":            validSpecDoc,
		"config.json":        `{"allow": {"bash": ["sort *"]}}`,
		"cases.tsv":          validCases,
		"research/sort.help": "-o FILE",
	}
}

func TestSpecMayHoldLeftoverItems(t *testing.T) {
	files := validSpecFiles()
	files["open_questions_or_items.md"] = "# Open questions and items\n"
	if found := specMessages(t, writeSpec(t, "001-sort-output", files)); len(found) != 0 {
		t.Fatalf("spec with open_questions_or_items.md flagged: %q", found)
	}
}

func specMessages(t *testing.T, dir string) []string {
	t.Helper()

	violations, err := CheckSpec(dir)
	if err != nil {
		t.Fatal(err)
	}

	found := []string{}
	for _, violation := range violations {
		found = append(found, strings.TrimPrefix(violation.Path, filepath.Dir(dir)+"/")+": "+violation.Message)
	}

	return found
}

func TestValidSpecPasses(t *testing.T) {
	if found := specMessages(t, writeSpec(t, "001-sort-output", validSpecFiles())); len(found) != 0 {
		t.Fatalf("valid spec flagged: %q", found)
	}
}

func TestSpecDirectoryName(t *testing.T) {
	for _, name := range []string{"1-sort", "001_sort", "001-Sort", "001-", "sort-output", "001-sort--output"} {
		found := specMessages(t, writeSpec(t, name, validSpecFiles()))
		if len(found) != 1 || !strings.Contains(found[0], "<3-digit id>-<kebab-case-slug>") {
			t.Errorf("%s: got %q", name, found)
		}
	}
}

func TestSpecMissingAndUnexpectedFiles(t *testing.T) {
	found := specMessages(t, writeSpec(t, "001-sort-output", map[string]string{"notes.txt": "x"}))
	want := []string{
		"001-sort-output/notes.txt: unexpected file, a spec holds only spec.md, config.json, cases.tsv, research/ " +
			"and open_questions_or_items.md",
		"001-sort-output/spec.md: missing, every spec has spec.md, config.json and cases.tsv",
		"001-sort-output/config.json: missing, every spec has spec.md, config.json and cases.tsv",
		"001-sort-output/cases.tsv: missing, every spec has spec.md, config.json and cases.tsv",
	}
	if strings.Join(found, "\n") != strings.Join(want, "\n") {
		t.Fatalf("want %q, got %q", want, found)
	}
}

func TestSpecDocumentShape(t *testing.T) {
	tests := map[string]struct {
		doc  string
		want string
	}{
		"wrong title id": {
			strings.Replace(validSpecDoc, "# 001 ", "# 002 ", 1),
			"the first line must be the title: # 001 <title>",
		},
		"missing section": {
			strings.Replace(validSpecDoc, "## Risks\nNone.\n", "", 1),
			"sections must be exactly, in order: ## Intent, ## Background, ## Research, ## Behaviour, ## Risks, " +
				"## Open questions",
		},
		"reordered sections": {
			strings.Replace(strings.Replace(validSpecDoc, "## Intent", "## Tmp", 1), "## Background", "## Intent", 1),
			"sections must be exactly, in order: ## Intent, ## Background, ## Research, ## Behaviour, ## Risks, " +
				"## Open questions",
		},
		"empty section": {
			strings.Replace(validSpecDoc, "## Risks\nNone.\n", "## Risks\n\n  \n", 1),
			"section Risks is empty, write 'None.' if there is nothing to say",
		},
	}

	for name, test := range tests {
		files := validSpecFiles()
		files["spec.md"] = test.doc
		found := specMessages(t, writeSpec(t, "001-sort-output", files))
		if len(found) != 1 || found[0] != "001-sort-output/spec.md: "+test.want {
			t.Errorf("%s: want %q, got %q", name, test.want, found)
		}
	}
}

func TestSpecConfigMustBeJSONObject(t *testing.T) {
	for _, config := range []string{"{", "[]", "3"} {
		files := validSpecFiles()
		files["config.json"] = config
		found := specMessages(t, writeSpec(t, "001-sort-output", files))
		want := "001-sort-output/config.json: must be a JSON object in the permission config schema " +
			"(directories, allow, deny)"
		if len(found) != 1 || found[0] != want {
			t.Errorf("config %q: got %q", config, found)
		}
	}
}

func TestSpecCaseRows(t *testing.T) {
	tests := map[string]string{
		"sort f\tall\tallow\t-":         "line 1: want 5 tab-separated columns: command, mode, verdict, reason-substring, spec-id",
		" \tall\tallow\t-\t001":         "line 1: empty command",
		"sort f\tbuild\tallow\t-\t001":  "line 1: mode must be default, plan, edit or all",
		"sort f\tall\tmaybe\t-\t001":    "line 1: verdict must be allow, ask, deny or silent",
		"sort f\tall\tallow\t\t001":     "line 1: reason-substring is empty, use - for none",
		"sort f\tall\tallow\t-\t002":    "line 1: spec-id must be 001",
		"# only a comment\n\n":          "no cases, a spec needs at least one case that pins its behaviour",
		"sort f\tdefault\tsilent\t-\t1": "line 1: spec-id must be 001",
	}

	for cases, want := range tests {
		files := validSpecFiles()
		files["cases.tsv"] = cases
		found := specMessages(t, writeSpec(t, "001-sort-output", files))
		if len(found) != 1 || found[0] != "001-sort-output/cases.tsv: "+want {
			t.Errorf("%q: want %q, got %q", cases, want, found)
		}
	}
}

func TestSpecUnreadableDirectoryIsAnError(t *testing.T) {
	if _, err := CheckSpec(filepath.Join(t.TempDir(), "001-missing")); err == nil {
		t.Fatal("expected an error for a missing directory")
	}
}

func TestCLISpec(t *testing.T) {
	valid := writeSpec(t, "001-sort-output", validSpecFiles())
	if code, out := runCLI("spec", valid); code != 0 || out != "guard: specs are well-formed\n" {
		t.Fatalf("valid spec: %d %q", code, out)
	}

	invalid := writeSpec(t, "002-x", map[string]string{})
	if code, out := runCLI("spec", valid, invalid); code != 1 || !strings.HasSuffix(out, "guard: 3 violation(s)\n") {
		t.Fatalf("invalid spec: %d %q", code, out)
	}

	if code, _ := runCLI("spec"); code != 2 {
		t.Fatalf("no dirs: %d", code)
	}

	if code, _ := runCLI("spec", filepath.Join(t.TempDir(), "003-gone")); code != 2 {
		t.Fatalf("missing dir: %d", code)
	}
}
