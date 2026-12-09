package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
)

type Options struct {
	GitWrapper string
	CWD        string
	Mode       string
}

func (options Options) LoadRules() (RuleSet, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return RuleSet{}, err
	}

	return LoadConfig(home, options.GitWrapper)
}

func (options Options) mustLoadRules() RuleSet {
	set, err := options.LoadRules()
	if err != nil {
		log.Fatal("cannot load ", ConfigPath("~"), ": ", err)
	}

	return set
}

func main() {
	var options Options

	flag.StringVar(
		&options.GitWrapper, "git-wrapper", "",
		"read-only git wrapper suggested instead of cd+git chains (disabled if empty)",
	)
	flag.StringVar(&options.CWD, "cwd", "", "working directory used to resolve relative paths")
	flag.StringVar(&options.Mode, "mode", ModeDefault, "permission mode: default, plan or edit")
	dumpRules := flag.Bool("dump-rules", false, "print the parsed config and exit")
	splitTarget := flag.String("split", "", "parse a command and print its calls and write targets")
	decideTarget := flag.String("decide", "", "print the decision for a bash command")
	flag.Usage = func() {
		fmt.Fprintf(
			flag.CommandLine.Output(),
			"Usage: %s [flags] < {\"kind\":\"bash|read|write|tool\",\"command\"|\"path\"|\"name\":...}\n\n"+
				"Config: %s\n\n",
			os.Args[0], ConfigPath("~"),
		)
		flag.PrintDefaults()
	}
	flag.Parse()

	switch options.Mode {
	case ModeDefault, ModePlan, ModeEdit:
	default:
		fmt.Fprintln(os.Stderr, "unknown --mode:", options.Mode)
		return
	}

	if *splitTarget != "" {
		printSplit(*splitTarget, options)
		return
	}

	if *decideTarget != "" {
		printDecision(*decideTarget, options)
		return
	}

	if *dumpRules {
		printRuleSet(os.Stdout, options.mustLoadRules(), options.CWD)
		return
	}

	RunCheck(options)
}

func resolveContext(cwdFlag string) (string, string) {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal("cannot resolve home directory: ", err)
	}

	cwd := cwdFlag
	if cwd == "" {
		resolved, err := os.Getwd()
		if err != nil {
			log.Fatal("cannot resolve working directory: ", err)
		}

		cwd = resolved
	}

	return cwd, home
}

func printSplit(command string, options Options) {
	cwd, home := resolveContext(options.CWD)

	parsed, err := ParseCommand(command)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot parse:", err)
		os.Exit(1)
	}

	for index, call := range parsed.Calls {
		marker := ""
		if call.Dynamic {
			marker = "  (dynamic)"
		}

		fmt.Printf("%d  %s%s\n", index+1, call.Display, marker)
	}

	set := options.mustLoadRules()
	roots := WriteRoots(cwd, home, set.Directories)
	directory, _ := TrackDirectory(parsed.Calls, cwd, home)

	for _, redirect := range CheckWrites(parsed.Writes, directory, home, roots, options.Mode) {
		verdict := "BLOCKED"
		if redirect.Allowed {
			verdict = "allowed"
		}

		fmt.Printf("   write %-8s %s -> %s\n", verdict, redirect.Target, redirect.Resolved)
	}
}

func printDecision(command string, options Options) {
	cwd, home := resolveContext(options.CWD)
	set := options.mustLoadRules()

	decision := Decide(command, cwd, home, set, options.Mode)

	if decision.Verdict == VerdictSilent {
		fmt.Println("verdict: silent (no opinion, the caller decides)")
		return
	}

	fmt.Printf("verdict: %s\n", decision.Verdict)
	fmt.Printf("reason:  %s\n", decision.Reason)
}

func printRuleSet(out io.Writer, set RuleSet, cwdFlag string) {
	cwd, home := resolveContext(cwdFlag)
	roots := WriteRoots(cwd, home, set.Directories)

	fmt.Fprintf(out, "directories (%d, incl. cwd)\n", len(roots))
	for _, root := range roots {
		fmt.Fprintf(out, "  %s\n", root)
	}

	printRules(out, "allow bash", set.Allow)
	printRules(out, "deny bash", set.Deny)
	printList(out, "allow tools", set.AllowTools)
	printList(out, "deny tools", set.DenyTools)

	fmt.Fprintf(out, "\nignored (%d)\n", len(set.Ignored))
	for _, entry := range set.Ignored {
		fmt.Fprintf(out, "  %-38s %s\n", entry.Reason, entry.Entry)
	}
}

func printRules(out io.Writer, name string, rules []Rule) {
	fmt.Fprintf(out, "\n%s (%d)\n", name, len(rules))
	for _, rule := range rules {
		kind := "exact"
		if rule.IsPrefix {
			kind = "prefix"
		}

		fmt.Fprintf(out, "  %-6s %s\n", kind, rule.Pattern)
	}
}

func printList(out io.Writer, name string, entries []string) {
	fmt.Fprintf(out, "\n%s (%d)\n", name, len(entries))
	for _, entry := range entries {
		fmt.Fprintf(out, "  %s\n", entry)
	}
}
