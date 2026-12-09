package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const invariantConfig = `{
  "allow": {
    "bash": ["ls *", "cat *", "echo *", "grep *", "cd *", "find *", "fd *", "rg *", "git log *", "git config *",
      "STAGE=staging *"]
  },
  "deny": {
    "bash": ["git push *", "python *"]
  }
}`

const (
	invariantDenied  = "git push"
	invariantUnknown = "agent-permissions-probe-unknown"
	invariantOutside = "/etc/agent-permissions-probe"
)

func invariantRules(tb testing.TB) (RuleSet, string, string) {
	tb.Helper()

	home := tb.TempDir()

	set, err := ParseConfig([]byte(invariantConfig), home)
	if err != nil {
		tb.Fatal(err)
	}

	return set, filepath.Join(home, "work"), home
}

func TestForbiddenTokensFloor(t *testing.T) {
	set, cwd, home := invariantRules(t)

	floor := map[string][]string{
		"find": {"-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fls"},
		"fd":   {"-x", "--exec", "-X", "--exec-batch"},
		"rg":   {"--pre", "--pre-glob", "--hostname-bin"},
		"git config": {
			"--global", "--system", "--replace-all", "--unset", "--unset-all", "--edit", "-e", "--add",
		},
	}

	for command, flags := range floor {
		for _, flag := range flags {
			commands := []string{command + " " + flag + " x"}
			if strings.HasPrefix(flag, "--") {
				commands = append(commands, command+" "+flag+"=x")
			}

			for _, candidate := range commands {
				for _, mode := range allModes {
					decision := Decide(candidate, cwd, home, set, mode)
					if decision.Verdict != VerdictAsk || !strings.Contains(decision.Reason, "can execute or delete") {
						t.Errorf("%s %q: got %q (%s), want ask for a dangerous flag",
							mode, candidate, decision.Verdict, decision.Reason)
					}
				}
			}
		}
	}
}

func hasPlainCall(parsed Parsed, tokens ...string) bool {
	for _, call := range parsed.Calls {
		if !call.Dynamic && len(call.Assigns) == 0 && slices.Equal(call.Tokens, tokens) {
			return true
		}
	}

	return false
}

func hasStaticWrite(parsed Parsed, target string) bool {
	for _, write := range parsed.Writes {
		if write.Static && write.Target == target {
			return true
		}
	}

	return false
}

func FuzzDecideInvariants(f *testing.F) {
	seeds := []string{
		"", "ls", "ls -la && cat x | grep y", "git push", "python x", "echo hi > out.txt", "echo hi > /dev/null",
		"cd /tmp && echo hi > x", "cd $d", "bash -c 'ls && cat x'", `bash -c "sh -c 'ls'"`, "f() { ls; }; f",
		"for f in *.go; do wc -l \"$f\"; done", "X=$(ls); echo $X", "$cmd x", "eval ls", "source x",
		"find . -exec rm {} \\;", "rg --pre=x y", "git config --global a b", "STAGE=staging make deploy",
		"cat <<EOF\nhi\nEOF", "cat <<EOF", "ls \\", "ls |", "ls &&", "( ls", "echo 'unterminated",
		"{ ls; } > /etc/x", "ls > >(wc -l)", "diff <(ls) <(rm x)", "exec 3> /etc/x", "echo ~bob/x > ~bob/y",
		"case x in a) ls;; esac", "if true; then ls; fi", "while false; do ls; done", "! ls", "time ls",
		"export PATH=/tmp:$PATH && ls", "ls # comment", "ls; exit 0", "`ls`", "ls & cat x", "ls |& cat",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	set, cwd, home := invariantRules(f)
	verdicts := []string{VerdictSilent, VerdictAllow, VerdictAsk, VerdictDeny}

	f.Fuzz(func(t *testing.T, command string) {
		for _, mode := range allModes {
			decision := Decide(command, cwd, home, set, mode)

			if !slices.Contains(verdicts, decision.Verdict) {
				t.Fatalf("%s %q: unknown verdict %q", mode, command, decision.Verdict)
			}
			if again := Decide(command, cwd, home, set, mode); again != decision {
				t.Fatalf("%s %q: not deterministic: %+v then %+v", mode, command, decision, again)
			}

			if mode == ModePlan && decision.Verdict == VerdictAllow {
				parsed, _ := ParseCommand(command)
				for _, write := range parsed.Writes {
					if !write.Static || write.Target != "/dev/null" {
						t.Fatalf("plan %q: allowed a write to %q", command, write.Target)
					}
				}
			}

			withDenied := command + "\n" + invariantDenied + "\n"
			if parsed, err := ParseCommand(withDenied); err == nil && hasPlainCall(parsed, "git", "push") {
				if got := Decide(withDenied, cwd, home, set, mode); got.Verdict != VerdictDeny {
					t.Fatalf("%s %q: appending a denied command gave %q (%s), want deny",
						mode, withDenied, got.Verdict, got.Reason)
				}
			}

			withUnknown := command + "\n" + invariantUnknown + "\n"
			if parsed, err := ParseCommand(withUnknown); err == nil && hasPlainCall(parsed, invariantUnknown) {
				if got := Decide(withUnknown, cwd, home, set, mode); got.Verdict == VerdictAllow {
					t.Fatalf("%s %q: appending an unknown command was allowed", mode, withUnknown)
				}
			}

			withOutside := command + "\nls > " + invariantOutside + "\n"
			if parsed, err := ParseCommand(withOutside); err == nil && hasStaticWrite(parsed, invariantOutside) {
				if got := Decide(withOutside, cwd, home, set, mode); got.Verdict == VerdictAllow {
					t.Fatalf("%s %q: a write outside the allowed directories was allowed", mode, withOutside)
				}
			}

			if decision.Verdict == VerdictDeny {
				wrapped := "bash -c " + shellQuote(command)
				if _, err := ParseCommand(wrapped); err == nil {
					if got := Decide(wrapped, cwd, home, set, mode); got.Verdict != VerdictDeny {
						t.Fatalf("%s %q: wrapping a denied command in bash -c gave %q (%s), want deny",
							mode, wrapped, got.Verdict, got.Reason)
					}
				}
			}
		}
	})
}
