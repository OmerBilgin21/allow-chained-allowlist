package main

import (
	"bytes"
	"errors"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const maxScriptDepth = 4

type Call struct {
	Assigns []string
	Tokens  []string
	Display string
	Dynamic bool
}

type WriteTarget struct {
	Target string
	Static bool
}

type Parsed struct {
	Calls  []Call
	Writes []WriteTarget
}

var shellInterpreters = map[string]bool{
	"sh":   true,
	"bash": true,
	"zsh":  true,
	"dash": true,
}

func ParseCommand(command string) (Parsed, error) {
	return parseScript(command, 0)
}

func parseScript(script string, depth int) (Parsed, error) {
	if depth > maxScriptDepth {
		return Parsed{}, errors.New("shell -c nesting is too deep")
	}

	file, err := syntax.NewParser().Parse(strings.NewReader(script), "")
	if err != nil {
		return Parsed{}, err
	}

	parsed := Parsed{}
	var walkErr error

	syntax.Walk(file, func(node syntax.Node) bool {
		if walkErr != nil {
			return false
		}

		switch node := node.(type) {
		case *syntax.Stmt:
			for _, redirect := range node.Redirs {
				if target, ok := writeTarget(redirect); ok {
					parsed.Writes = append(parsed.Writes, target)
				}
			}
		case *syntax.DeclClause:
			// export/declare/local/readonly surface as ordinary calls so they
			// go through the allow/deny/ask pipeline; walking continues so
			// substitutions inside the assigned values are still checked.
			parsed.Calls = append(parsed.Calls, buildDeclCall(node))

		case *syntax.CallExpr:
			if len(node.Args) == 0 {
				return true
			}

			call := buildCall(node)

			if script, ok := inlineScript(call, node); ok {
				nested, err := parseScript(script, depth+1)
				if err != nil {
					walkErr = err
					return false
				}

				parsed.Calls = append(parsed.Calls, nested.Calls...)
				parsed.Writes = append(parsed.Writes, nested.Writes...)
				return true
			}

			parsed.Calls = append(parsed.Calls, call)
		}

		return true
	})

	if walkErr != nil {
		return Parsed{}, walkErr
	}

	return parsed, nil
}

func buildCall(node *syntax.CallExpr) Call {
	call := Call{Display: printNode(node)}

	for _, assign := range node.Assigns {
		call.Assigns = append(call.Assigns, printNode(assign))
	}

	for index, word := range node.Args {
		value, static := wordValue(word)
		if index == 0 && !static {
			call.Dynamic = true
		}

		call.Tokens = append(call.Tokens, value)
	}

	return call
}

func buildDeclCall(node *syntax.DeclClause) Call {
	call := Call{Display: printNode(node)}

	if node.Variant != nil {
		call.Tokens = append(call.Tokens, node.Variant.Value)
	}
	for _, assign := range node.Args {
		call.Tokens = append(call.Tokens, printNode(assign))
	}
	for _, assign := range node.Assigns {
		call.Tokens = append(call.Tokens, printNode(assign))
	}

	return call
}

func inlineScript(call Call, node *syntax.CallExpr) (string, bool) {
	if call.Dynamic || !shellInterpreters[call.Tokens[0]] {
		return "", false
	}

	for index := 1; index < len(node.Args)-1; index++ {
		flag := call.Tokens[index]
		if !strings.HasPrefix(flag, "-") || strings.HasPrefix(flag, "--") ||
			!strings.Contains(flag, "c") {
			continue
		}

		script, static := wordValue(node.Args[index+1])
		return script, static
	}

	return "", false
}

func writeTarget(redirect *syntax.Redirect) (WriteTarget, bool) {
	switch redirect.Op {
	case syntax.RdrOut, syntax.AppOut, syntax.RdrInOut, syntax.RdrClob, syntax.AppClob,
		syntax.RdrAll, syntax.RdrAllClob, syntax.AppAll, syntax.AppAllClob:
	case syntax.DplOut:
		value, static := wordValue(redirect.Word)
		if static && (value == "-" || isNumber(value)) {
			return WriteTarget{}, false
		}
	default:
		return WriteTarget{}, false
	}

	value, static := wordValue(redirect.Word)

	return WriteTarget{Target: value, Static: static}, true
}

func wordValue(word *syntax.Word) (string, bool) {
	value := strings.Builder{}

	for _, part := range word.Parts {
		switch part := part.(type) {
		case *syntax.Lit:
			value.WriteString(unescape(part.Value, false))
		case *syntax.SglQuoted:
			if part.Dollar {
				return printNode(word), false
			}

			value.WriteString(part.Value)
		case *syntax.DblQuoted:
			for _, inner := range part.Parts {
				lit, ok := inner.(*syntax.Lit)
				if !ok {
					return printNode(word), false
				}

				value.WriteString(unescape(lit.Value, true))
			}
		default:
			return printNode(word), false
		}
	}

	return value.String(), true
}

func unescape(raw string, quoted bool) string {
	if !strings.Contains(raw, `\`) {
		return raw
	}

	out := strings.Builder{}

	for index := 0; index < len(raw); index++ {
		char := raw[index]
		if char != '\\' || index+1 == len(raw) {
			out.WriteByte(char)
			continue
		}

		next := raw[index+1]
		if quoted && !strings.ContainsRune("$`\"\\\n", rune(next)) {
			out.WriteByte(char)
			continue
		}

		if next != '\n' {
			out.WriteByte(next)
		}

		index++
	}

	return out.String()
}

func printNode(node syntax.Node) string {
	buffer := bytes.Buffer{}
	if err := syntax.NewPrinter(syntax.SingleLine(true)).Print(&buffer, node); err != nil {
		return ""
	}

	return strings.TrimSpace(buffer.String())
}

func isNumber(value string) bool {
	if value == "" {
		return false
	}

	for index := 0; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}

	return true
}
