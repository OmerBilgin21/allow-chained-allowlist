package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout))
}

func run(args []string, out io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(out, "usage: guard diff|coverage|spec [flags]")
		return 2
	}

	switch args[0] {
	case "diff":
		return runDiff(args[1:], out)
	case "coverage":
		return runCoverage(args[1:], out)
	case "spec":
		return runSpec(args[1:], out)
	default:
		fmt.Fprintln(out, "unknown subcommand:", args[0])
		return 2
	}
}

func runDiff(args []string, out io.Writer) int {
	flags := flag.NewFlagSet("diff", flag.ContinueOnError)
	flags.SetOutput(out)
	repo := flags.String("repo", ".", "repository to check")
	base := flags.String("base", "main", "base ref the change is compared against")
	allowProtected := flags.Bool("allow-protected", false, "owner override: protected paths may change")
	allowTestChange := flags.Bool("allow-test-change", false, "owner override: existing test lines may change")
	approved := flags.String("approved", "", "ref holding the owner-approved specs/ and research/ for this branch")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	options := Options{AllowProtected: *allowProtected, AllowTestChange: *allowTestChange, Approved: *approved}
	violations, err := CheckDiff(*repo, *base, options)
	if err != nil {
		fmt.Fprintln(out, "guard:", err)
		return 2
	}

	return report(out, violations, "guard: diff against "+*base+" is clean")
}

func runCoverage(args []string, out io.Writer) int {
	flags := flag.NewFlagSet("coverage", flag.ContinueOnError)
	flags.SetOutput(out)
	profile := flags.String("profile", "", "coverage profile in go text format")
	minimum := flags.Float64("min", 90, "minimum total statement coverage in percent")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	data, err := os.ReadFile(*profile)
	if err != nil {
		fmt.Fprintln(out, "guard:", err)
		return 2
	}

	percent, err := CoveragePercent(string(data))
	if err != nil {
		fmt.Fprintln(out, "guard:", err)
		return 2
	}

	if percent < *minimum {
		fmt.Fprintf(out, "guard: coverage %.1f%% is below %.1f%%. Add tests that exercise the code you added; "+
			"do not lower the threshold.\n", percent, *minimum)
		return 1
	}

	fmt.Fprintf(out, "guard: coverage %.1f%% (minimum %.1f%%)\n", percent, *minimum)
	return 0
}

func runSpec(dirs []string, out io.Writer) int {
	if len(dirs) == 0 {
		fmt.Fprintln(out, "usage: guard spec <spec dir>...")
		return 2
	}

	violations := []Violation{}
	for _, dir := range dirs {
		found, err := CheckSpec(dir)
		if err != nil {
			fmt.Fprintln(out, "guard:", err)
			return 2
		}
		violations = append(violations, found...)
	}

	return report(out, violations, "guard: specs are well-formed")
}

func report(out io.Writer, violations []Violation, clean string) int {
	if len(violations) == 0 {
		fmt.Fprintln(out, clean)
		return 0
	}

	for _, violation := range violations {
		fmt.Fprintf(out, "%s: %s\n", violation.Path, violation.Message)
	}

	fmt.Fprintf(out, "guard: %d violation(s)\n", len(violations))
	return 1
}
