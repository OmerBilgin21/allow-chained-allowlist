package main

import (
	"path/filepath"
	"strings"
	"testing"
)

const variablesConfig = `{
  "allow": {
    "bash": ["ls *", "cat *", "sort *", "printf *", "echo *"]
  },
  "deny": {
    "bash": ["python *"]
  }
}`

func variablesRules(t *testing.T) (RuleSet, string, string) {
	t.Helper()

	home := t.TempDir()
	cwd := filepath.Join(home, "work")

	set, err := ParseConfig([]byte(variablesConfig), home)
	if err != nil {
		t.Fatal(err)
	}

	return set, cwd, home
}

func variablesDecide(t *testing.T, command string, mode string) (string, string) {
	t.Helper()

	set, cwd, home := variablesRules(t)
	decision := Decide(command, cwd, home, set, mode)

	return decision.Verdict, decision.Reason
}

func TestVariablesWriteOnlyWithoutUse(t *testing.T) {
	cases := []struct {
		command string
		want    string
	}{
		{"T=x; T=y", VerdictAllow},
		{"T=x; T+=y", VerdictAllow},
		{"T=x; T=(a b)", VerdictAllow},
		{"T=x; unset T", VerdictSilent},
		{"printf -v U %s -o", VerdictAllow},
		{"declare U=-o", VerdictSilent},
	}

	for _, tc := range cases {
		for _, mode := range allModes {
			if verdict, reason := variablesDecide(t, tc.command, mode); verdict != tc.want {
				t.Errorf("%s %q: verdict = %q (%s), want %q without a later use",
					mode, tc.command, verdict, reason, tc.want)
			}
		}
	}
}

func TestVariablesNewNamePinsTheSecondWrite(t *testing.T) {
	verdict, reason := variablesDecide(t, `T=a; T=b; T=c; cat "$T"`, ModeDefault)
	if verdict != VerdictDeny || !strings.Contains(reason, "new name") {
		t.Errorf("verdict = %q (%s), want deny with a new-name reason", verdict, reason)
	}
	if !strings.Contains(reason, "T=b") {
		t.Errorf("reason %q does not name the second write T=b", reason)
	}
	if strings.Contains(reason, "T=c") {
		t.Errorf("reason %q names the third write instead of the second", reason)
	}
}

func TestVariablesSeedDoesNotCollideWithInnerWrite(t *testing.T) {
	inner := `bash -c ` + shellQuote(`T=2; cat "$T"`)
	command := "T=q bash -c " + shellQuote(inner)

	for _, mode := range allModes {
		if verdict, reason := variablesDecide(t, command, mode); verdict != VerdictAllow {
			t.Errorf("%s %q: verdict = %q (%s), want allow", mode, command, verdict, reason)
		}
	}
}

func TestVariablesDifferentNamesDoNotCollide(t *testing.T) {
	command := `cat "$Z"; T=x; bash -c 'U=1; cat "$U"'`

	for _, mode := range allModes {
		if verdict, reason := variablesDecide(t, command, mode); verdict != VerdictAllow {
			t.Errorf("%s %q: verdict = %q (%s), want allow for distinct inner and outer names",
				mode, command, verdict, reason)
		}
	}
}

func TestVariablesNamerefOnlyAliasesUsedNames(t *testing.T) {
	verdict, reason := variablesDecide(t, `declare -n R=Z; cat "$Q"`, ModeDefault)
	if verdict != VerdictAsk || !strings.Contains(reason, "not in the allowlist") {
		t.Errorf("verdict = %q (%s), want ask for an unmatched declare without an alias use", verdict, reason)
	}
}

func TestVariablesPipelineAssignmentIsNotRecorded(t *testing.T) {
	for _, command := range []string{`T=-o | sort "$T" f`, `T=-o |& sort "$T" f`} {
		for _, mode := range allModes {
			if verdict, reason := variablesDecide(t, command, mode); verdict != VerdictAllow {
				t.Errorf("%s %q: verdict = %q (%s), want allow for a pipeline-segment assignment",
					mode, command, verdict, reason)
			}
		}
	}
}

func TestVariablesSeedDoesNotTriggerBodyConflict(t *testing.T) {
	command := `T=q bash -c 'for i in 1; do T=2; cat "$T"; done'`

	verdict, reason := variablesDecide(t, command, ModeDefault)
	if verdict != VerdictAsk || !strings.Contains(reason, "only known at runtime") {
		t.Errorf("verdict = %q (%s), want ask for the ambiguous seed-and-reassign value", verdict, reason)
	}
}

func TestVariablesArrayElementsAreWalked(t *testing.T) {
	verdict, reason := variablesDecide(t, `T=( $(python x.py) ); cat "$T"`, ModeDefault)
	if verdict != VerdictDeny || !strings.Contains(reason, "denied by the permission config") {
		t.Errorf("verdict = %q (%s), want deny for the denied command inside the array", verdict, reason)
	}
}

func TestVariablesPrintfVWithoutName(t *testing.T) {
	for _, mode := range allModes {
		if verdict, reason := variablesDecide(t, "printf -v", mode); verdict != VerdictAllow {
			t.Errorf("%s: verdict = %q (%s), want allow for printf -v without a name", mode, verdict, reason)
		}
	}
}

func TestVariablesAskReasonHasNoCorrection(t *testing.T) {
	verdict, reason := variablesDecide(t, `T=$(ls); cat "$T"`, ModeDefault)
	if verdict != VerdictAsk {
		t.Fatalf("verdict = %q (%s), want ask", verdict, reason)
	}
	if reason != `the value of T is only known at runtime: cat "$T"` {
		t.Errorf("reason = %q, want the plain ask without a corrected call", reason)
	}
}

func TestVariablesUnquotedCorrectionQuotesTheRightToken(t *testing.T) {
	verdict, reason := variablesDecide(t, `T=x; cat $T z`, ModeDefault)
	if verdict != VerdictDeny || !strings.Contains(reason, "not quoted") {
		t.Fatalf("verdict = %q (%s), want deny not quoted", verdict, reason)
	}
	if !strings.Contains(reason, `corrected: cat "$T" z`) {
		t.Errorf("reason %q does not carry the corrected call with only the expansion quoted", reason)
	}
}

func TestVariablesLoopValueReasonUsesTheCall(t *testing.T) {
	verdict, reason := variablesDecide(t, `for f in -o; do :; done; sort "$f" x`, ModeDefault)
	if verdict != VerdictDeny || !strings.Contains(reason, "use the value directly") {
		t.Fatalf("verdict = %q (%s), want deny", verdict, reason)
	}
	if !strings.Contains(reason, `sort "$f" x`) {
		t.Errorf("reason %q does not show the call that uses the loop variable", reason)
	}
}

func TestVariablesLetWriterDeniesOnUse(t *testing.T) {
	for _, mode := range allModes {
		verdict, reason := variablesDecide(t, `let U=-o; sort "$U" x`, mode)
		if verdict != VerdictDeny || !strings.Contains(reason, "assign it as") {
			t.Errorf("%s: verdict = %q (%s), want deny with an assign-it-as reason", mode, verdict, reason)
		}
		if !strings.Contains(reason, "let U=-o") {
			t.Errorf("reason %q does not show the let clause", reason)
		}
	}
}

func TestVariablesArrayWriterFormsDenyOnUse(t *testing.T) {
	for _, command := range []string{`mapfile -t U; sort "$U" x`, `getopts ab U; sort "$U" x`} {
		for _, mode := range allModes {
			verdict, reason := variablesDecide(t, command, mode)
			if verdict != VerdictDeny || !strings.Contains(reason, "assign it as") {
				t.Errorf("%s %q: verdict = %q (%s), want deny with an assign-it-as reason",
					mode, command, verdict, reason)
			}
		}
	}
}

func TestVariablesInnerWriteUsedOutsideDenies(t *testing.T) {
	for _, mode := range allModes {
		verdict, reason := variablesDecide(t, `bash -c 'T=x'; cat "$T"`, mode)
		if verdict != VerdictDeny || !strings.Contains(reason, "different name") {
			t.Errorf("%s: verdict = %q (%s), want deny with a different-name reason", mode, verdict, reason)
		}
	}
}

func TestVariablesOuterUseOfUnrelatedNameStaysOpaque(t *testing.T) {
	for _, mode := range allModes {
		verdict, reason := variablesDecide(t, `bash -c 'T=x'; cat "$Z"`, mode)
		if verdict != VerdictAllow {
			t.Errorf("%s: verdict = %q (%s), want allow for an unrelated outer use", mode, verdict, reason)
		}
	}
}
