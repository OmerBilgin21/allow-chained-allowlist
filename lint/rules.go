//go:build ruleguard

package lint

import "github.com/quasilyte/go-ruleguard/dsl"

func protocolExit(m dsl.Matcher) {
	m.Match(`log.Fatal($*_)`, `log.Fatalf($*_)`, `log.Fatalln($*_)`, `os.Exit($_)`).
		Where(!m.File().Name.Matches(`^main\.go$`) && !m.File().Name.Matches(`_test\.go$`)).
		Report("only main.go may exit the process. The protocol must exit 0 with empty stdout on any error: " +
			"return a silent Decision{} or an error to the caller instead")
}

func stdoutWrites(m dsl.Matcher) {
	m.Match(`fmt.Print($*_)`, `fmt.Printf($*_)`, `fmt.Println($*_)`, `os.Stdout`).
		Where(!m.File().Name.Matches(`^(main|check)\.go$`) && !m.File().Name.Matches(`_test\.go$`)).
		Report("stdout is the protocol channel, only main.go and check.go write to it. " +
			"Return values instead and let the caller print")
}

func allowOutsidePolicy(m dsl.Matcher) {
	m.Match(`Decision{Verdict: VerdictAllow, $*_}`, `Decision{$*_, Verdict: VerdictAllow}`).
		Where(!m.File().Name.Matches(`^match\.go$`) && !m.File().Name.Matches(`_test\.go$`)).
		Report("allow verdicts are only produced by the policy in match.go. " +
			"Add a precedence step there (and document it in AGENTS.md) instead of allowing from here")
}

func panics(m dsl.Matcher) {
	m.Match(`panic($_)`).
		Where(!m.File().Name.Matches(`_test\.go$`)).
		Report("a panic exits non-zero and breaks the protocol. Return a silent Decision{} or an error instead")
}
