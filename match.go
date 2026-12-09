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
			name := token
			if equals := strings.Index(name, "="); equals > 0 {
				name = name[:equals]
			}

			for _, candidate := range forbidden {
				if name == candidate {
					return token
				}
			}
		}
	}

	return ""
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

func Decide(command string, cwd string, home string, set RuleSet, mode string) Decision {
	parsed, err := ParseCommand(command)
	if err != nil {
		return Decision{}
	}

	calls := parsed.Calls

	forcedAsk := ""
	unmatched := ""
	forbidden := ""
	forbiddenCall := ""

	directory := cwd
	changedDirectory := false
	wrapperCalls := []string{}

	for _, call := range calls {
		if call.Dynamic {
			if forcedAsk == "" {
				forcedAsk = "the command name is only known at runtime: " + call.Display
			}

			continue
		}

		tokens := NormalizeTokens(call.Tokens)

		if MatchesRule(tokens, set.Deny) {
			return Decision{Verdict: VerdictDeny, Reason: "denied by the permission config: " + call.Display}
		}

		if codeRunners[tokens[0]] && forcedAsk == "" {
			forcedAsk = tokens[0] + " runs code that cannot be checked: " + call.Display
		}

		if target, isCd := CdTarget(tokens); isCd {
			changedDirectory = true
			directory = ResolveDirectory(target, directory, home)
		} else if changedDirectory {
			if wrapped := GitWrapperCall(tokens, directory, set.GitWrapper); wrapped != "" {
				wrapperCalls = append(wrapperCalls, wrapped)
			}
		}

		withAssigns := append(append([]string{}, call.Assigns...), tokens...)
		if !IsAllowedCommand(tokens, set.Allow) && !MatchesRule(withAssigns, set.Allow) {
			if unmatched == "" {
				unmatched = call.Display
			}

			continue
		}

		if forbidden == "" {
			if token := HasForbiddenToken(tokens); token != "" {
				forbidden = token
				forbiddenCall = call.Display
			}
		}
	}

	if len(wrapperCalls) > 0 {
		return Decision{Verdict: VerdictDeny, Reason: GitWrapperReason(wrapperCalls)}
	}

	if forcedAsk != "" {
		return Decision{Verdict: VerdictAsk, Reason: forcedAsk}
	}

	if unmatched != "" {
		if len(calls) > 1 {
			return Decision{Verdict: VerdictAsk, Reason: "not in the allowlist: " + unmatched}
		}

		return Decision{}
	}

	roots := WriteRoots(cwd, home, set.Directories)

	// A cd to an unresolvable target (dynamic, -, glob) leaves the directory
	// unknown; relative static write targets then cannot be checked.
	if directory == "" {
		for _, write := range parsed.Writes {
			if write.Static && !filepath.IsAbs(write.Target) {
				reason := "cd changed to an unknown directory, so the relative write target " +
					"cannot be checked: " + write.Target
				return Decision{Verdict: VerdictAsk, Reason: reason}
			}
		}
	}

	for _, redirect := range CheckWrites(parsed.Writes, directory, home, roots, mode) {
		if redirect.Allowed {
			continue
		}

		reason := "writes outside your allowed directories: " + redirect.Target +
			" resolves to " + redirect.Resolved
		if mode == ModePlan {
			reason = "plan mode does not auto-approve writes: " + redirect.Target
		}

		return Decision{Verdict: VerdictAsk, Reason: reason}
	}

	if forbidden != "" {
		return Decision{
			Verdict: VerdictAsk,
			Reason:  forbidden + " can execute or delete, so this is not auto-approved: " + forbiddenCall,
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
