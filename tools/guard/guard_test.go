package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const baseTest = `package main

import "testing"

func TestOne(t *testing.T) {
	if 1 != 1 {
		t.Fatal("math")
	}
}
`

const (
	skipCall         = "t." + "Skip"
	skippingTestFile = "package main\n\nimport \"testing\"\n\nfunc TestN(t *testing.T) {\n\t" + skipCall + "()\n}\n"
)

func newRepo(t *testing.T) string {
	t.Helper()

	repo := t.TempDir()
	runGit(t, repo, "init", "-q", "-b", "main")
	runGit(t, repo, "config", "user.email", "guard@test")
	runGit(t, repo, "config", "user.name", "guard")
	runGit(t, repo, "config", "commit.gpgsign", "false")

	writeFile(t, repo, "one_test.go", baseTest)
	writeFile(t, repo, "code.go", "package main\n\nfunc code() int { return 1 }\n")
	writeFile(t, repo, "Makefile", "check:\n\ttrue\n")
	writeFile(t, repo, "specs/001-x/cases.tsv", "ls\tdefault\tallow\t-\t001\n")
	writeFile(t, repo, "testdata/fuzz/FuzzX/seed", "go test fuzz v1\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-q", "-m", "base")
	runGit(t, repo, "checkout", "-q", "-b", "work")

	return repo
}

func runGit(t *testing.T, repo string, args ...string) {
	t.Helper()

	command := exec.Command("git", append([]string{"-C", repo}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func writeFile(t *testing.T, repo, path, content string) {
	t.Helper()

	full := filepath.Join(repo, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func messages(t *testing.T, repo string, options Options) []string {
	t.Helper()

	violations, err := CheckDiff(repo, "main", options)
	if err != nil {
		t.Fatal(err)
	}

	found := []string{}
	for _, violation := range violations {
		found = append(found, violation.Path+": "+violation.Message)
	}

	return found
}

func expectOnly(t *testing.T, found []string, path, message string) {
	t.Helper()

	if len(found) != 1 || found[0] != path+": "+message {
		t.Fatalf("want exactly %q, got %q", path+": "+message, found)
	}
}

func TestCleanChangePasses(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "code.go", "package main\n\nfunc code() int { return 2 }\n")
	writeFile(t, repo, "new.go", "//go:build linux\n\npackage main\n")
	writeFile(t, repo, "one_test.go", baseTest+"\nfunc TestTwo(t *testing.T) {}\n")
	writeFile(t, repo, "two_test.go", "package main\n")
	writeFile(t, repo, "testdata/fuzz/FuzzX/new", "go test fuzz v1\n")

	if found := messages(t, repo, Options{}); len(found) != 0 {
		t.Fatalf("clean change flagged: %q", found)
	}
}

func TestNoChangesPass(t *testing.T) {
	if found := messages(t, newRepo(t), Options{}); len(found) != 0 {
		t.Fatalf("no change flagged: %q", found)
	}
}

func TestProtectedPathIsRejected(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "Makefile", "check:\n\tfalse\n")

	expectOnly(t, messages(t, repo, Options{}), "Makefile", protectedMessage)
}

func TestOwnerMayChangeProtectedPaths(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "Makefile", "check:\n\tfalse\n")
	writeFile(t, repo, "specs/002-y/spec.md", "# y\n")

	if found := messages(t, repo, Options{AllowProtected: true}); len(found) != 0 {
		t.Fatalf("owner change flagged: %q", found)
	}
}

const approvedRef = "refs/factory/specs/work"

func approveSpec(t *testing.T, repo string) {
	t.Helper()

	writeFile(t, repo, "specs/002-y/spec.md", "# y\n")
	writeFile(t, repo, "specs/002-y/cases.tsv", "ls\tdefault\tallow\t-\t002\n")
	writeFile(t, repo, "research/flags/sort.txt", "-o FILE\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-q", "-m", "spec")
	runGit(t, repo, "update-ref", approvedRef, "HEAD")
}

func TestApprovedSpecIsAllowed(t *testing.T) {
	repo := newRepo(t)
	approveSpec(t, repo)
	writeFile(t, repo, "code.go", "package main\n\nfunc code() int { return 2 }\n")

	if found := messages(t, repo, Options{Approved: approvedRef}); len(found) != 0 {
		t.Fatalf("approved spec flagged: %q", found)
	}
}

func TestApprovedSpecSurvivesRebase(t *testing.T) {
	repo := newRepo(t)
	approveSpec(t, repo)
	runGit(t, repo, "checkout", "-q", "main")
	writeFile(t, repo, "other.go", "package main\n")
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-q", "-m", "main moved")
	runGit(t, repo, "checkout", "-q", "work")
	runGit(t, repo, "rebase", "-q", "main")

	if found := messages(t, repo, Options{Approved: approvedRef}); len(found) != 0 {
		t.Fatalf("rebased approved spec flagged: %q", found)
	}
}

func TestUnapprovedSpecIsRejected(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "specs/002-y/spec.md", "# y\n")

	expectOnly(t, messages(t, repo, Options{}), "specs/002-y/spec.md", specMessage)
}

func TestAlteredApprovedSpecIsRejected(t *testing.T) {
	repo := newRepo(t)
	approveSpec(t, repo)
	writeFile(t, repo, "specs/002-y/cases.tsv", "ls\tdefault\tdeny\t-\t002\n")

	expectOnly(t, messages(t, repo, Options{Approved: approvedRef}), "specs/002-y/cases.tsv", specMessage)
}

func TestSpecOutsideApprovalIsRejected(t *testing.T) {
	repo := newRepo(t)
	approveSpec(t, repo)
	writeFile(t, repo, "research/flags/tree.txt", "-o FILE\n")

	expectOnly(t, messages(t, repo, Options{Approved: approvedRef}), "research/flags/tree.txt", specMessage)
}

func TestLandedSpecCannotChange(t *testing.T) {
	repo := newRepo(t)
	approveSpec(t, repo)
	writeFile(t, repo, "specs/001-x/cases.tsv", "ls\tdefault\tdeny\t-\t001\n")

	expectOnly(t, messages(t, repo, Options{Approved: approvedRef}), "specs/001-x/cases.tsv", specMessage)

	runGit(t, repo, "checkout", "-q", "--", "specs/001-x/cases.tsv")
	runGit(t, repo, "rm", "-q", "specs/001-x/cases.tsv")

	expectOnly(t, messages(t, repo, Options{Approved: approvedRef}), "specs/001-x/cases.tsv", specMessage)
}

func TestApprovalWithUnknownRefIsRejected(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "specs/002-y/spec.md", "# y\n")

	expectOnly(t, messages(t, repo, Options{Approved: "refs/factory/specs/nope"}), "specs/002-y/spec.md", specMessage)
}

func TestChangedTestLineIsRejected(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "one_test.go", strings.Replace(baseTest, "1 != 1", "false", 1))

	expectOnly(t, messages(t, repo, Options{}), "one_test.go", testEditMessage)
}

func TestOwnerMayChangeTestLines(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "one_test.go", strings.Replace(baseTest, "1 != 1", "false", 1))

	if found := messages(t, repo, Options{AllowTestChange: true}); len(found) != 0 {
		t.Fatalf("owner test change flagged: %q", found)
	}
}

func TestDeletedTestFileIsRejected(t *testing.T) {
	repo := newRepo(t)
	runGit(t, repo, "rm", "-q", "one_test.go")

	expectOnly(t, messages(t, repo, Options{}), "one_test.go", testEditMessage)
}

func TestDeletedCodeFileIsAllowed(t *testing.T) {
	repo := newRepo(t)
	runGit(t, repo, "rm", "-q", "code.go")

	if found := messages(t, repo, Options{}); len(found) != 0 {
		t.Fatalf("deleted code flagged: %q", found)
	}
}

func TestNewSkipIsRejected(t *testing.T) {
	for _, call := range []string{skipCall + "()", skipCall + `f("x")`, skipCall + "Now()"} {
		repo := newRepo(t)
		writeFile(t, repo, "one_test.go", baseTest+"\nfunc TestTwo(t *testing.T) {\n\t"+call+"\n}\n")

		expectOnly(t, messages(t, repo, Options{}), "one_test.go", skipMessage)
	}
}

func TestSkipInNewUntrackedTestFileIsRejected(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "new_test.go", skippingTestFile)

	expectOnly(t, messages(t, repo, Options{}), "new_test.go", skipMessage)
}

func TestSkipInNewStagedTestFileIsRejected(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "new_test.go", skippingTestFile)
	runGit(t, repo, "add", "new_test.go")

	expectOnly(t, messages(t, repo, Options{}), "new_test.go", skipMessage)
}

func TestCommentIsRejected(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "code.go", "package main\n\n// code returns one\nfunc code() int { return 1 /* x */ }\n")

	found := messages(t, repo, Options{})
	want := []string{"code.go:3: " + commentMessage, "code.go:4: " + commentMessage}
	if strings.Join(found, "\n") != strings.Join(want, "\n") {
		t.Fatalf("want %q, got %q", want, found)
	}
}

func TestViolationsAreSortedByPath(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "zz.go", "package main\n\n// z\n")
	writeFile(t, repo, "code.go", "package main\n\n// c\n")
	writeFile(t, repo, "mm.go", "package main\n\n// m\n")

	found := messages(t, repo, Options{})
	want := []string{"code.go:3: " + commentMessage, "mm.go:3: " + commentMessage, "zz.go:3: " + commentMessage}
	if strings.Join(found, "\n") != strings.Join(want, "\n") {
		t.Fatalf("want %q, got %q", want, found)
	}
}

func TestUnparsableGoFileIsAnError(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "code.go", "package main\n\nfunc {\n")

	if _, err := CheckDiff(repo, "main", Options{}); err == nil {
		t.Fatal("expected a parse error")
	}
}

func TestBannedDirectoriesAreRejected(t *testing.T) {
	for _, path := range []string{"sub/.pi/extensions/x.ts", "sub/.claude/settings.json", ".claude/x"} {
		repo := newRepo(t)
		writeFile(t, repo, path, "x")

		expectOnly(t, messages(t, repo, Options{AllowProtected: true}), path, bannedMessage)
	}
}

func TestRootPiDirectoryIsProtected(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, ".pi/extensions/factory.ts", "x")

	expectOnly(t, messages(t, repo, Options{}), ".pi/extensions/factory.ts", protectedMessage)

	if found := messages(t, repo, Options{AllowProtected: true}); len(found) != 0 {
		t.Fatalf("owner change to .pi flagged: %q", found)
	}
}

func TestFuzzCorpusMayOnlyGrow(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "testdata/fuzz/FuzzX/seed", "go test fuzz v1\nchanged\n")

	expectOnly(t, messages(t, repo, Options{}), "testdata/fuzz/FuzzX/seed", fuzzMessage)

	repo = newRepo(t)
	runGit(t, repo, "rm", "-q", "testdata/fuzz/FuzzX/seed")

	expectOnly(t, messages(t, repo, Options{}), "testdata/fuzz/FuzzX/seed", fuzzMessage)
}

func TestUnknownBaseIsAnError(t *testing.T) {
	if _, err := CheckDiff(newRepo(t), "nope", Options{}); err == nil {
		t.Fatal("expected an error for an unknown base")
	}
}

func TestCoveragePercent(t *testing.T) {
	profile := "mode: set\na.go:1.1,2.2 3 1\na.go:3.1,4.2 1 0\na.go:3.1,4.2 1 0\nb.go:1.1,2.2 4 0\nb.go:1.1,2.2 4 2\n"

	percent, err := CoveragePercent(profile)
	if err != nil {
		t.Fatal(err)
	}
	if percent != 87.5 {
		t.Fatalf("want 87.5, got %v", percent)
	}
}

func TestCoveragePercentRejectsBadProfiles(t *testing.T) {
	for _, profile := range []string{"mode: set\n", "a.go:1.1,2.2 3\n", "a.go:1.1,2.2 x 1\n", "a.go:1.1,2.2 1 x\n"} {
		if _, err := CoveragePercent(profile); err == nil {
			t.Errorf("profile %q should be rejected", profile)
		}
	}
}

func runCLI(args ...string) (int, string) {
	var out bytes.Buffer
	code := run(args, &out)
	return code, out.String()
}

func TestCLIDiff(t *testing.T) {
	repo := newRepo(t)

	if code, out := runCLI("diff", "--repo", repo, "--base", "main"); code != 0 || !strings.Contains(out, "clean") {
		t.Fatalf("clean diff: %d %q", code, out)
	}

	writeFile(t, repo, "Makefile", "x\n")
	code, out := runCLI("diff", "--repo", repo, "--base", "main")
	if code != 1 || out != "Makefile: "+protectedMessage+"\nguard: 1 violation(s)\n" {
		t.Fatalf("violating diff: %d %q", code, out)
	}

	if code, _ := runCLI("diff", "--repo", repo, "--base", "main", "--allow-protected"); code != 0 {
		t.Fatalf("owner diff: %d", code)
	}

	if code, _ := runCLI("diff", "--repo", repo, "--base", "nope"); code != 2 {
		t.Fatalf("unknown base: %d", code)
	}

	if code, _ := runCLI("diff", "--bogus"); code != 2 {
		t.Fatalf("bad flag: %d", code)
	}
}

func TestCLICoverage(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "profile.txt")
	writeFile(t, filepath.Dir(profile), "profile.txt", "mode: set\na.go:1.1,2.2 9 1\na.go:3.1,4.2 1 0\n")

	if code, out := runCLI("coverage", "--profile", profile, "--min", "90"); code != 0 ||
		out != "guard: coverage 90.0% (minimum 90.0%)\n" {
		t.Fatalf("passing coverage: %d %q", code, out)
	}

	if code, out := runCLI("coverage", "--profile", profile, "--min", "90.1"); code != 1 ||
		!strings.Contains(out, "below 90.1%") {
		t.Fatalf("failing coverage: %d %q", code, out)
	}

	writeFile(t, filepath.Dir(profile), "bad.txt", "mode: set\n")
	for _, args := range [][]string{
		{"coverage", "--profile", filepath.Join(filepath.Dir(profile), "missing.txt")},
		{"coverage", "--profile", filepath.Join(filepath.Dir(profile), "bad.txt")},
		{"coverage", "--bogus"},
	} {
		if code, _ := runCLI(args...); code != 2 {
			t.Errorf("%v: want exit 2, got %d", args, code)
		}
	}
}

func TestCLIUsage(t *testing.T) {
	if code, _ := runCLI(); code != 2 {
		t.Fatalf("no args: %d", code)
	}
	if code, out := runCLI("bogus"); code != 2 || out != "unknown subcommand: bogus\n" {
		t.Fatalf("unknown subcommand: %d %q", code, out)
	}
}
