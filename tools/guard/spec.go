package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var specDirPattern = regexp.MustCompile(`^(\d{3})-[a-z0-9]+(-[a-z0-9]+)*$`)

var specNameMessage = "spec directories are named <3-digit id>-<kebab-case-slug>, e.g. 001-sort-output"

var specSections = []string{"Intent", "Background", "Research", "Behaviour", "Risks", "Open questions"}

var specFiles = map[string]bool{
	"spec.md": true, "config.json": true, "cases.tsv": true, "research": true, "open_questions_or_items.md": true,
}

var unexpectedSpecFileMessage = "unexpected file, a spec holds only spec.md, config.json, cases.tsv, research/ " +
	"and open_questions_or_items.md"

var (
	caseModes    = map[string]bool{"default": true, "plan": true, "edit": true, "all": true}
	caseVerdicts = map[string]bool{"allow": true, "ask": true, "deny": true, "silent": true}
)

func CheckSpec(dir string) ([]Violation, error) {
	name := filepath.Base(filepath.Clean(dir))
	match := specDirPattern.FindStringSubmatch(name)
	if match == nil {
		return []Violation{{Path: dir, Message: specNameMessage}}, nil
	}
	id := match[1]

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	violations := []Violation{}
	add := func(path, message string) {
		violations = append(violations, Violation{Path: filepath.Join(dir, path), Message: message})
	}

	present := map[string]bool{}
	for _, entry := range entries {
		present[entry.Name()] = true
		if !specFiles[entry.Name()] {
			add(entry.Name(), unexpectedSpecFileMessage)
		}
	}

	for _, file := range []string{"spec.md", "config.json", "cases.tsv"} {
		if !present[file] {
			add(file, "missing, every spec has spec.md, config.json and cases.tsv")
		}
	}

	if present["spec.md"] {
		data, err := os.ReadFile(filepath.Join(dir, "spec.md"))
		if err != nil {
			return nil, err
		}
		for _, message := range specDocumentProblems(string(data), id) {
			add("spec.md", message)
		}
	}

	if present["config.json"] {
		data, err := os.ReadFile(filepath.Join(dir, "config.json"))
		if err != nil {
			return nil, err
		}
		config := map[string]any{}
		if json.Unmarshal(data, &config) != nil {
			add("config.json", "must be a JSON object in the permission config schema (directories, allow, deny)")
		}
	}

	if present["cases.tsv"] {
		data, err := os.ReadFile(filepath.Join(dir, "cases.tsv"))
		if err != nil {
			return nil, err
		}
		for _, message := range caseProblems(string(data), id) {
			add("cases.tsv", message)
		}
	}

	return violations, nil
}

func specDocumentProblems(text, id string) []string {
	problems := []string{}
	lines := strings.Split(text, "\n")

	if !strings.HasPrefix(lines[0], "# "+id+" ") {
		problems = append(problems, "the first line must be the title: # "+id+" <title>")
	}

	bodies := map[string]string{}
	order := []string{}
	current := ""
	for _, line := range lines[1:] {
		if heading, ok := strings.CutPrefix(line, "## "); ok {
			current = strings.TrimSpace(heading)
			order = append(order, current)
			continue
		}
		if current != "" {
			bodies[current] += strings.TrimSpace(line)
		}
	}

	if strings.Join(order, "|") != strings.Join(specSections, "|") {
		problems = append(problems, "sections must be exactly, in order: ## "+strings.Join(specSections, ", ## "))
	}

	for _, section := range specSections {
		if _, ok := bodies[section]; ok && bodies[section] == "" {
			problems = append(problems, "section "+section+" is empty, write 'None.' if there is nothing to say")
		}
	}

	return problems
}

func caseProblems(text, id string) []string {
	problems := []string{}
	rows := 0

	for index, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rows++

		where := "line " + strconv.Itoa(index+1) + ": "
		fields := strings.Split(line, "\t")
		if len(fields) != 5 {
			problems = append(problems, where+"want 5 tab-separated columns: command, mode, verdict, reason-substring, spec-id")
			continue
		}
		if strings.TrimSpace(fields[0]) == "" {
			problems = append(problems, where+"empty command")
		}
		if !caseModes[fields[1]] {
			problems = append(problems, where+"mode must be default, plan, edit or all")
		}
		if !caseVerdicts[fields[2]] {
			problems = append(problems, where+"verdict must be allow, ask, deny or silent")
		}
		if fields[3] == "" {
			problems = append(problems, where+"reason-substring is empty, use - for none")
		}
		if fields[4] != id {
			problems = append(problems, where+"spec-id must be "+id)
		}
	}

	if rows < 1 {
		problems = append(problems, "no cases, a spec needs at least one case that pins its behaviour")
	}

	return problems
}
