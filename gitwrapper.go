package main

import (
	"path/filepath"
	"strings"
)

var gitWrapperSubcommands = map[string]bool{
	"log":       true,
	"show":      true,
	"diff":      true,
	"status":    true,
	"blame":     true,
	"ls-files":  true,
	"ls-tree":   true,
	"describe":  true,
	"shortlog":  true,
	"cat-file":  true,
	"grep":      true,
	"rev-parse": true,
}

// TrackDirectory follows cd calls through the parsed command and returns the
// directory writes would land in, plus whether any cd happened. The returned
// directory is "" when a cd target could not be resolved.
func TrackDirectory(calls []Call, cwd string, home string) (string, bool) {
	directory := cwd
	changed := false

	for _, call := range calls {
		if call.Dynamic {
			continue
		}

		if target, isCd := CdTarget(call.Tokens); isCd {
			changed = true
			directory = ResolveDirectory(target, directory, home)
		}
	}

	return directory, changed
}

func CdTarget(tokens []string) (string, bool) {
	if len(tokens) == 0 || tokens[0] != "cd" {
		return "", false
	}

	if len(tokens) == 1 {
		return "", true
	}

	return tokens[1], true
}

func ResolveDirectory(target string, directory string, home string) string {
	if target == "-" || strings.ContainsAny(target, "$`*?") {
		return ""
	}

	if target == "" {
		return home
	}

	resolved := ResolvePath(target, directory, home)
	if !filepath.IsAbs(resolved) {
		return ""
	}

	return resolved
}

func GitWrapperCall(tokens []string, directory string, gitWrapper string) string {
	if gitWrapper == "" || len(tokens) < 2 || tokens[0] != "git" || !gitWrapperSubcommands[tokens[1]] {
		return ""
	}

	target := "<dir>"
	if directory != "" {
		target = shellQuote(directory)
	}

	quoted := make([]string, 0, len(tokens)-1)
	for _, token := range tokens[1:] {
		quoted = append(quoted, shellQuote(token))
	}

	return gitWrapper + " " + target + " " + strings.Join(quoted, " ")
}

func GitWrapperReason(calls []string) string {
	return "cd followed by git is blocked. " +
		"Run the git part through the read-only wrapper instead, each call as its own shell call, " +
		"not chained with anything:\n" +
		strings.Join(calls, "\n") +
		"\nRun the rest of the original command as separate calls."
}

func shellQuote(value string) string {
	if value != "" && !strings.ContainsAny(value, " \t'\"$`\\*?;&|<>()") {
		return value
	}

	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
