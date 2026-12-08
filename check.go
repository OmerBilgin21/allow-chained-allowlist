package main

import (
	"encoding/json"
	"io"
	"os"
)

type checkInput struct {
	Kind    string `json:"kind"`
	Command string `json:"command"`
	Path    string `json:"path"`
	Name    string `json:"name"`
}

type checkOutput struct {
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
}

func RunCheck(options Options) {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return
	}

	input := checkInput{}
	if err := json.Unmarshal(raw, &input); err != nil {
		return
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return
	}

	cwd := options.CWD
	if cwd == "" {
		cwd = home
	}

	set, err := options.LoadRules()
	if err != nil {
		return
	}

	decision := DecideInput(input, cwd, home, set, options.Mode)
	if decision.Verdict == VerdictSilent {
		return
	}

	encoded, err := json.Marshal(checkOutput(decision))
	if err != nil {
		return
	}

	os.Stdout.Write(encoded)
}

func DecideInput(input checkInput, cwd string, home string, set RuleSet, mode string) Decision {
	switch input.Kind {
	case "bash":
		if input.Command == "" {
			return Decision{}
		}

		return Decide(input.Command, cwd, home, set, mode)
	case "read":
		return DecidePath(false, input.Path, cwd, home, set, mode)
	case "write":
		return DecidePath(true, input.Path, cwd, home, set, mode)
	case "tool":
		return DecideTool(input.Name, set)
	}

	return Decision{}
}
