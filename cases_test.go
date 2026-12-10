package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type caseRow struct {
	line    int
	command string
	modes   []string
	verdict string
	reason  string
	spec    string
}

var caseModes = []string{ModeDefault, ModePlan, ModeEdit}

func loadCaseRows(t *testing.T, path string) []caseRow {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	rows := []caseRow{}
	for index, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}

		fields := strings.Split(line, "\t")
		if len(fields) != 5 {
			t.Fatalf("%s:%d: want 5 tab-separated columns, got %d", path, index+1, len(fields))
		}

		row := caseRow{line: index + 1, command: fields[0], verdict: fields[2], reason: fields[3], spec: fields[4]}
		switch fields[1] {
		case "all":
			row.modes = caseModes
		case ModeDefault, ModePlan, ModeEdit:
			row.modes = []string{fields[1]}
		default:
			t.Fatalf("%s:%d: unknown mode %q", path, index+1, fields[1])
		}

		switch row.verdict {
		case VerdictAllow, VerdictAsk, VerdictDeny:
		case "silent":
			row.verdict = VerdictSilent
		default:
			t.Fatalf("%s:%d: unknown verdict %q", path, index+1, row.verdict)
		}

		if row.reason == "-" {
			row.reason = ""
		}

		rows = append(rows, row)
	}

	return rows
}

func caseHome(t *testing.T, config []byte) (string, string) {
	t.Helper()

	home := t.TempDir()
	cwd := filepath.Join(home, "work")
	configDir := filepath.Join(home, ".config", "agent-permissions")

	for _, directory := range []string{cwd, filepath.Join(home, "projects"), configDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(configDir, "config.json"), config, 0o644); err != nil {
		t.Fatal(err)
	}

	return home, cwd
}

func TestCases(t *testing.T) {
	directories, err := filepath.Glob(filepath.Join("specs", "*"))
	if err != nil {
		t.Fatal(err)
	}

	for _, directory := range directories {
		t.Run(filepath.Base(directory), func(t *testing.T) {
			t.Parallel()

			config, err := os.ReadFile(filepath.Join(directory, "config.json"))
			if err != nil {
				t.Fatal(err)
			}

			home, cwd := caseHome(t, config)
			for _, row := range loadCaseRows(t, filepath.Join(directory, "cases.tsv")) {
				for _, mode := range row.modes {
					verdict, reason := decide(t, home, cwd, mode, row.command)
					if verdict != row.verdict || !strings.Contains(reason, row.reason) {
						t.Errorf("cases.tsv:%d [%s] %s mode %s: want %q containing %q, got %q: %s",
							row.line, row.spec, row.command, mode, row.verdict, row.reason, verdict, reason)
					}
				}
			}
		})
	}
}
