package main

import (
	"path/filepath"
	"strings"
)

var sandboxableAwks = map[string]bool{
	"awk":  true,
	"gawk": true,
}

var awkUnsafeOptions = []string{
	"-d", "--dump-variables", "-p", "--profile", "-o", "--pretty-print", "-D", "--debug", "-l", "--load",
}

func SandboxedAwkCall(tokens []string) string {
	if !sandboxableAwks[filepath.Base(tokens[0])] || (len(tokens) > 1 && tokens[1] == "--sandbox") {
		return ""
	}

	quoted := []string{shellQuote(tokens[0]), "--sandbox"}
	for _, token := range tokens[1:] {
		quoted = append(quoted, shellQuote(token))
	}

	return strings.Join(quoted, " ")
}

func AwkSandboxReason(calls []string) string {
	return "awk without --sandbox can run commands and write files, so it is blocked. " +
		"Run it with --sandbox as the first option instead, nothing else changes:\n" + strings.Join(calls, "\n")
}
