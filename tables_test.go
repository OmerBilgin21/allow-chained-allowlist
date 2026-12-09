package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

const tableConfig = `{
  "allow": {
    "bash": ["ls *", "eval *", "source *", ". *", "sh *", "bash *", "zsh *", "dash *"]
  },
  "deny": {
    "bash": ["python *"]
  }
}`

func tableRules(t *testing.T) (RuleSet, string, string) {
	t.Helper()

	home := t.TempDir()

	set, err := ParseConfig([]byte(tableConfig), home)
	if err != nil {
		t.Fatal(err)
	}

	return set, home + "/work", home
}

func TestInertBuiltinsCeiling(t *testing.T) {
	ceiling := []string{":", "[", "break", "continue", "exit", "false", "read", "return", "shift", "test", "true", "wait"}

	if got := slices.Sorted(maps.Keys(inertBuiltins)); !slices.Equal(got, ceiling) {
		t.Errorf("inertBuiltins = %q, want exactly %q", got, ceiling)
	}

	set, cwd, home := tableRules(t)

	for _, builtin := range ceiling {
		command := "ls && " + builtin + " x"
		for _, mode := range allModes {
			if decision := Decide(command, cwd, home, set, mode); decision.Verdict != VerdictAllow {
				t.Errorf("%s %q: got %q (%s), want allow for an inert builtin",
					mode, command, decision.Verdict, decision.Reason)
			}
		}
	}
}

func TestCodeRunnersFloor(t *testing.T) {
	set, cwd, home := tableRules(t)

	for _, runner := range []string{"eval", "source", "."} {
		for _, command := range []string{runner + " x", "ls && " + runner + " x"} {
			for _, mode := range allModes {
				decision := Decide(command, cwd, home, set, mode)
				if decision.Verdict != VerdictAsk || !strings.Contains(decision.Reason, "runs code that cannot be checked") {
					t.Errorf("%s %q: got %q (%s), want ask even though %s is allowlisted",
						mode, command, decision.Verdict, decision.Reason, runner)
				}
			}
		}
	}
}

func TestShellInterpretersFloor(t *testing.T) {
	set, cwd, home := tableRules(t)

	for _, interpreter := range []string{"sh", "bash", "zsh", "dash"} {
		for _, command := range []string{interpreter + " -c 'python x'", "ls && " + interpreter + " -lc 'ls; python x'"} {
			for _, mode := range allModes {
				decision := Decide(command, cwd, home, set, mode)
				if decision.Verdict != VerdictDeny {
					t.Errorf("%s %q: got %q (%s), want deny because the inline script must be parsed",
						mode, command, decision.Verdict, decision.Reason)
				}
			}
		}
	}
}
