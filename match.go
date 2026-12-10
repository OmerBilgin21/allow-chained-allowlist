package main

import (
	"path/filepath"
	"strings"
)

const (
	VerdictSilent = ""
	VerdictAllow  = "allow"
	VerdictAsk    = "ask"
	VerdictDeny   = "deny"
)

const (
	ModeDefault = "default"
	ModePlan    = "plan"
	ModeEdit    = "edit"
)

type Decision struct {
	Verdict string
	Reason  string
}

var gitOptionsWithValue = map[string]bool{
	"-C":          true,
	"-c":          true,
	"--git-dir":   true,
	"--work-tree": true,
	"--namespace": true,
}

var gitStandaloneOptions = map[string]bool{
	"--no-pager": true,
	"--paginate": true,
	"--bare":     true,
}

var forbiddenTokens = map[string][]string{
	"find": {"-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fls"},
	"fd":   {"-x", "--exec", "-X", "--exec-batch"},
	"rg":   {"--pre", "--pre-glob", "--hostname-bin"},
	"git config": {
		"--global", "--system", "--replace-all", "--unset", "--unset-all", "--edit", "-e", "--add",
	},
	"git diff": {"--output"},
	"git log":  {"--output"},
	"git show": {"--output"},
	"sort":     {"-o", "--output"},
	"tree":     {"-o"},
	"awk":      awkUnsafeOptions,
	"gawk":     awkUnsafeOptions,
}

var inertBuiltins = map[string]bool{
	"read":     true,
	"test":     true,
	"[":        true,
	"true":     true,
	"false":    true,
	":":        true,
	"shift":    true,
	"break":    true,
	"continue": true,
	"exit":     true,
	"return":   true,
	"wait":     true,
}

var codeRunners = map[string]bool{
	"eval":   true,
	"source": true,
	".":      true,
}

func NormalizeTokens(tokens []string) []string {
	if len(tokens) == 0 || tokens[0] != "git" {
		return tokens
	}

	normalized := []string{tokens[0]}
	index := 1

	for index < len(tokens) {
		token := tokens[index]

		if gitOptionsWithValue[token] {
			index += 2
			continue
		}

		if gitStandaloneOptions[token] {
			index++
			continue
		}

		if equals := strings.Index(token, "="); equals > 0 && gitOptionsWithValue[token[:equals]] {
			index++
			continue
		}

		break
	}

	if index > len(tokens) {
		index = len(tokens)
	}

	return append(normalized, tokens[index:]...)
}

func MatchesRule(tokens []string, rules []Rule) bool {
	command := strings.Join(tokens, " ")

	for _, rule := range rules {
		if command == rule.Pattern {
			return true
		}

		if rule.IsPrefix && strings.HasPrefix(command, rule.Pattern+" ") {
			return true
		}
	}

	return false
}

func IsAllowedCommand(tokens []string, rules []Rule) bool {
	return MatchesRule(tokens, rules) || (len(tokens) > 0 && inertBuiltins[tokens[0]])
}

func HasForbiddenToken(tokens []string) string {
	for command, forbidden := range forbiddenTokens {
		commandTokens := strings.Fields(command)

		if !hasTokenPrefix(tokens, commandTokens) {
			continue
		}

		for _, token := range tokens[len(commandTokens):] {
			if matchesForbiddenFlag(token, forbidden) {
				return token
			}
		}
	}

	return ""
}

func matchesForbiddenFlag(token string, forbidden []string) bool {
	name, _, _ := strings.Cut(token, "=")
	shortGroup := len(token) > 1 && token[0] == '-' && token[1] != '-'

	for _, flag := range forbidden {
		switch {
		case name == flag:
			return true
		case strings.HasPrefix(flag, "--") && len(name) > 2 && strings.HasPrefix(flag, name):
			return true
		case len(flag) == 2 && shortGroup && strings.ContainsRune(token[1:], rune(flag[1])):
			return true
		}
	}

	return false
}

func hasTokenPrefix(tokens []string, prefix []string) bool {
	if len(tokens) < len(prefix) {
		return false
	}

	for index, token := range prefix {
		if tokens[index] != token {
			return false
		}
	}

	return true
}

type callScan struct {
	forcedAsk        string
	unmatched        string
	forbidden        string
	forbiddenCall    string
	directory        string
	changedDirectory bool
	wrapperCalls     []string
	awkCalls         []string
}

func scanCalls(calls []Call, set RuleSet, cwd string, home string) (callScan, Decision, bool) {
	scan := callScan{directory: cwd, wrapperCalls: []string{}}

	for _, call := range calls {
		deny, denied := scan.classify(call, set, home)
		if denied {
			return callScan{}, deny, false
		}
	}

	return scan, Decision{}, true
}

func (scan *callScan) classify(call Call, set RuleSet, home string) (Decision, bool) {
	if call.Dynamic {
		if scan.forcedAsk == "" {
			scan.forcedAsk = "the command name is only known at runtime: " + call.Display
		}

		return Decision{}, false
	}

	tokens := NormalizeTokens(call.Tokens)

	if MatchesRule(tokens, set.Deny) {
		return Decision{Verdict: VerdictDeny, Reason: "denied by the permission config: " + call.Display}, true
	}

	if sandboxed := SandboxedAwkCall(tokens); sandboxed != "" {
		scan.awkCalls = append(scan.awkCalls, sandboxed)
	}

	if codeRunners[tokens[0]] && scan.forcedAsk == "" {
		scan.forcedAsk = tokens[0] + " runs code that cannot be checked: " + call.Display
	}

	if target, isCd := CdTarget(tokens); isCd {
		scan.changedDirectory = true
		scan.directory = ResolveDirectory(target, scan.directory, home)
	} else if scan.changedDirectory {
		if wrapped := GitWrapperCall(tokens, scan.directory, set.GitWrapper); wrapped != "" {
			scan.wrapperCalls = append(scan.wrapperCalls, wrapped)
		}
	}

	withAssigns := append(append([]string{}, call.Assigns...), tokens...)
	if !IsAllowedCommand(tokens, set.Allow) && !MatchesRule(withAssigns, set.Allow) {
		if scan.unmatched == "" {
			scan.unmatched = call.Display
		}

		return Decision{}, false
	}

	if scan.forbidden == "" {
		if token := HasForbiddenToken(tokens); token != "" {
			scan.forbidden = token
			scan.forbiddenCall = call.Display
		}
	}

	return Decision{}, false
}

func checkWrites(parsed Parsed, scan callScan, cwd string, home string, set RuleSet, mode string) (Decision, bool) {
	roots := WriteRoots(cwd, home, set.Directories)

	if scan.directory == "" {
		for _, write := range parsed.Writes {
			if write.Static && !filepath.IsAbs(write.Target) {
				reason := "cd changed to an unknown directory, so the relative write target " +
					"cannot be checked: " + write.Target
				return Decision{Verdict: VerdictAsk, Reason: reason}, false
			}
		}
	}

	for _, redirect := range CheckWrites(parsed.Writes, scan.directory, home, roots, mode) {
		if redirect.Allowed {
			continue
		}

		reason := "writes outside your allowed directories: " + redirect.Target +
			" resolves to " + redirect.Resolved
		if mode == ModePlan {
			reason = "plan mode does not auto-approve writes: " + redirect.Target
		}

		return Decision{Verdict: VerdictAsk, Reason: reason}, false
	}

	return Decision{}, true
}

func Decide(command string, cwd string, home string, set RuleSet, mode string) Decision {
	parsed, err := ParseCommand(command)
	if err != nil {
		return Decision{}
	}

	scan, deny, ok := scanCalls(parsed.Calls, set, cwd, home)
	if !ok {
		return deny
	}

	if len(scan.wrapperCalls) > 0 {
		return Decision{Verdict: VerdictDeny, Reason: GitWrapperReason(scan.wrapperCalls)}
	}

	if len(scan.awkCalls) > 0 {
		return Decision{Verdict: VerdictDeny, Reason: AwkSandboxReason(scan.awkCalls)}
	}

	if reason, ok := firstIssue(parsed.Issues, tierDenyForm); ok {
		return Decision{Verdict: VerdictDeny, Reason: reason}
	}

	if reason, ok := firstIssue(parsed.Issues, tierAmbient); ok {
		return Decision{Verdict: VerdictDeny, Reason: reason}
	}

	if scan.forcedAsk != "" {
		return Decision{Verdict: VerdictAsk, Reason: scan.forcedAsk}
	}

	if reason, ok := firstIssue(parsed.Issues, tierAsk); ok {
		return Decision{Verdict: VerdictAsk, Reason: reason}
	}

	if scan.unmatched != "" {
		if len(parsed.Calls) > 1 {
			return Decision{Verdict: VerdictAsk, Reason: "not in the allowlist: " + scan.unmatched}
		}

		return Decision{}
	}

	if write, ok := checkWrites(parsed, scan, cwd, home, set, mode); !ok {
		return write
	}

	if scan.forbidden != "" {
		return Decision{
			Verdict: VerdictAsk,
			Reason:  scan.forbidden + " can execute or delete, so this is not auto-approved: " + scan.forbiddenCall,
		}
	}

	return Decision{Verdict: VerdictAllow, Reason: "every part of this command matches the allowlist"}
}

func DecidePath(
	write bool, target string, cwd string, home string, set RuleSet, mode string,
) Decision {
	if target == "" {
		target = cwd
	}

	resolved := ResolvePath(target, cwd, home)
	if !IsInsideRoots(resolved, WriteRoots(cwd, home, set.Directories)) {
		return Decision{}
	}

	if !write {
		return Decision{Verdict: VerdictAllow, Reason: "inside an allowed directory: " + resolved}
	}

	if mode != ModeEdit {
		return Decision{}
	}

	return Decision{
		Verdict: VerdictAllow,
		Reason:  "edit mode, inside an allowed directory: " + resolved,
	}
}

func DecideTool(name string, set RuleSet) Decision {
	if MatchesTool(name, set.DenyTools) {
		return Decision{Verdict: VerdictDeny, Reason: "denied by the permission config: " + name}
	}

	if MatchesTool(name, set.AllowTools) {
		return Decision{Verdict: VerdictAllow, Reason: "allowed by the permission config: " + name}
	}

	return Decision{}
}
