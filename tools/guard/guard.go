package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Options struct {
	AllowProtected  bool
	AllowTestChange bool
	Approved        string
}

type Violation struct {
	Path    string
	Message string
}

type Change struct {
	Status byte
	Path   string
}

var protectedPaths = []string{
	"invariants_test.go",
	"tables_test.go",
	"cases_test.go",
	"specs/",
	"research/",
	"tools/guard/",
	"lint/",
	".golangci.yml",
	"Makefile",
	".github/",
	"AGENTS.md",
	".pi/",
	"scripts/",
}

var specPaths = []string{"specs/", "research/"}

var bannedSegments = []string{".pi", ".claude"}

var ownedRootSegments = map[string]bool{".pi": true}

var (
	protectedMessage = sentences(
		"protected path, only the owner changes it.",
		"Revert this change; if the task truly needs it, stop and explain why in the PR description instead",
	)
	testEditMessage = sentences(
		"existing test lines must not be removed or changed, tests may only grow.",
		"Restore the original lines and add new tests instead",
	)
	skipMessage = sentences(
		"new t.Skip calls are not allowed, a skipped test proves nothing.",
		"Make the test pass or remove the new test",
	)
	commentMessage = sentences(
		"comments are not allowed in code.",
		"Remove it and make the code say what it does (names, small functions)",
	)
	bannedMessage = sentences(
		"agent configuration directories must never be committed here,",
		"they would load with full permissions. Delete it",
	)
	fuzzMessage = "fuzz corpus entries are regression inputs and may only be added, never changed or removed"
	specMessage = sentences(
		"specs/ and research/ hold what the owner approved for this branch and must match it exactly.",
		"Restore the approved version: git checkout <approved ref> -- <path>; if the spec looks wrong, stop and say why",
	)
)

func sentences(parts ...string) string {
	return strings.Join(parts, " ")
}

func CheckDiff(repo string, base string, options Options) ([]Violation, error) {
	mergeBase, err := git(repo, "merge-base", base, "HEAD")
	if err != nil {
		return nil, err
	}
	mergeBase = strings.TrimSpace(mergeBase)

	changes, err := changedFiles(repo, mergeBase)
	if err != nil {
		return nil, err
	}

	violations := []Violation{}

	for _, change := range changes {
		found, err := checkChange(repo, mergeBase, change, options)
		if err != nil {
			return nil, err
		}
		violations = append(violations, found...)
	}

	return violations, nil
}

func checkChange(repo, mergeBase string, change Change, options Options) ([]Violation, error) {
	violations, err := pathViolations(repo, change, options)
	if err != nil {
		return nil, err
	}

	if change.Status == 'D' || !strings.HasSuffix(change.Path, ".go") {
		return violations, nil
	}

	found, err := goViolations(repo, mergeBase, change, options)
	if err != nil {
		return nil, err
	}

	return append(violations, found...), nil
}

func pathViolations(repo string, change Change, options Options) ([]Violation, error) {
	violations := []Violation{}
	add := func(message string) {
		violations = append(violations, Violation{Path: change.Path, Message: message})
	}

	if hasBannedSegment(change.Path) {
		add(bannedMessage)
	}

	if strings.HasPrefix(change.Path, "testdata/fuzz/") && change.Status != 'A' {
		add(fuzzMessage)
	}

	if !options.AllowProtected && isProtected(change.Path) {
		approved, err := isApproved(repo, options.Approved, change)
		if err != nil {
			return nil, err
		}
		switch {
		case approved:
		case hasAnyPrefix(change.Path, specPaths):
			add(specMessage)
		default:
			add(protectedMessage)
		}
	}

	if change.Status == 'D' && strings.HasSuffix(change.Path, "_test.go") && !options.AllowTestChange {
		add(testEditMessage)
	}

	return violations, nil
}

func goViolations(repo, mergeBase string, change Change, options Options) ([]Violation, error) {
	violations := []Violation{}
	add := func(message string) {
		violations = append(violations, Violation{Path: change.Path, Message: message})
	}

	lines, err := commentLines(filepath.Join(repo, change.Path))
	if err != nil {
		return nil, err
	}
	for _, line := range lines {
		violations = append(violations, Violation{
			Path: change.Path + ":" + strconv.Itoa(line), Message: commentMessage,
		})
	}

	if !strings.HasSuffix(change.Path, "_test.go") {
		return violations, nil
	}

	removed, added, err := diffLines(repo, mergeBase, change.Path)
	if err != nil {
		return nil, err
	}

	if removed > 0 && change.Status == 'M' && !options.AllowTestChange {
		add(testEditMessage)
	}

	for _, line := range added {
		if strings.Contains(line, ".Skip(") || strings.Contains(line, ".Skipf(") || strings.Contains(line, ".SkipNow(") {
			add(skipMessage)
			break
		}
	}

	return violations, nil
}

func isProtected(path string) bool {
	return hasAnyPrefix(path, protectedPaths)
}

func hasAnyPrefix(path string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if path == prefix || (strings.HasSuffix(prefix, "/") && strings.HasPrefix(path, prefix)) {
			return true
		}
	}

	return false
}

func hasBannedSegment(path string) bool {
	for index, segment := range strings.Split(path, "/") {
		for _, banned := range bannedSegments {
			if segment == banned && (index > 0 || !ownedRootSegments[segment]) {
				return true
			}
		}
	}

	return false
}

func isApproved(repo, ref string, change Change) (bool, error) {
	if ref == "" || change.Status == 'D' || !hasAnyPrefix(change.Path, specPaths) {
		return false, nil
	}

	approved, err := git(repo, "show", ref+":"+change.Path)
	if err != nil {
		return false, nil
	}

	content, err := os.ReadFile(filepath.Join(repo, change.Path))
	if err != nil {
		return false, err
	}

	return string(content) == approved, nil
}

func commentLines(path string) ([]int, error) {
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, path, nil, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}

	lines := []int{}
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if strings.HasPrefix(comment.Text, "//go:") {
				continue
			}
			lines = append(lines, fileSet.Position(comment.Pos()).Line)
		}
	}

	return lines, nil
}

func diffLines(repo, mergeBase, path string) (int, []string, error) {
	output, err := git(repo, "diff", "--no-color", "--no-ext-diff", "-U0", mergeBase, "--", path)
	if err != nil {
		return 0, nil, err
	}

	removed := 0
	added := []string{}
	for _, line := range strings.Split(output, "\n") {
		switch {
		case strings.HasPrefix(line, "---"), strings.HasPrefix(line, "+++"):
		case strings.HasPrefix(line, "-"):
			removed++
		case strings.HasPrefix(line, "+"):
			added = append(added, line[1:])
		}
	}

	if len(added) == 0 && removed == 0 {
		content, err := os.ReadFile(filepath.Join(repo, path))
		if err != nil {
			return 0, nil, err
		}
		if _, err := git(repo, "cat-file", "-e", mergeBase+":"+path); err != nil {
			added = strings.Split(string(content), "\n")
		}
	}

	return removed, added, nil
}

func changedFiles(repo, mergeBase string) ([]Change, error) {
	tracked, err := git(repo, "diff", "--name-status", "--no-renames", mergeBase)
	if err != nil {
		return nil, err
	}

	untracked, err := git(repo, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}

	changes := []Change{}
	for _, line := range strings.Split(strings.TrimSpace(tracked), "\n") {
		status, path, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		changes = append(changes, Change{Status: status[0], Path: path})
	}

	for _, path := range strings.Split(strings.TrimSpace(untracked), "\n") {
		if path != "" {
			changes = append(changes, Change{Status: 'A', Path: path})
		}
	}

	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	return changes, nil
}

func git(repo string, args ...string) (string, error) {
	full := append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null"}, args...)
	command := exec.Command("git", full...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr

	if err := command.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}

	return stdout.String(), nil
}

func CoveragePercent(profile string) (float64, error) {
	blocks := map[string][2]int{}

	for _, line := range strings.Split(profile, "\n") {
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) != 3 {
			return 0, errors.New("malformed coverage line: " + line)
		}

		statements, err := strconv.Atoi(fields[1])
		if err != nil {
			return 0, errors.New("malformed coverage line: " + line)
		}
		count, err := strconv.Atoi(fields[2])
		if err != nil {
			return 0, errors.New("malformed coverage line: " + line)
		}

		previous := blocks[fields[0]]
		blocks[fields[0]] = [2]int{statements, max(previous[1], count)}
	}

	total, covered := 0, 0
	for _, block := range blocks {
		total += block[0]
		if block[1] > 0 {
			covered += block[0]
		}
	}

	if total == 0 {
		return 0, errors.New("coverage profile has no statements")
	}

	return 100 * float64(covered) / float64(total), nil
}
