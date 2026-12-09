package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

const (
	probeArg       = "probe-arg"
	probeFile      = "agent-permissions-probe.txt"
	probeOutside   = "/agent-permissions-probe-outside/" + probeFile
	fuzzSeed       = 20261209
	fuzzRounds     = 25
	fuzzMaxDepth   = 3
	maxInlineDepth = 2
)

var allModes = []string{ModeDefault, ModePlan, ModeEdit}

type userConfig struct {
	home    string
	set     RuleSet
	rawDirs []string
}

type sample struct {
	command string
	want    string
}

func loadUserConfig(t *testing.T) userConfig {
	t.Helper()

	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}

	configPath := ConfigPath(home)

	data, err := os.ReadFile(configPath)
	if errors.Is(err, fs.ErrNotExist) {
		t.Skipf("no config at %s", configPath)
	}
	if err != nil {
		t.Fatalf("cannot read %s: %v", configPath, err)
	}

	set, err := ParseConfig(data, home)
	if err != nil {
		t.Fatalf("%s is not valid: %v", configPath, err)
	}

	raw := configFile{}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("%s is not valid: %v", configPath, err)
	}

	return userConfig{home: home, set: set, rawDirs: raw.Directories}
}

func verdictFor(t *testing.T, home, cwd, mode, command string) (string, string) {
	t.Helper()

	result := runTool(t, home, cwd, "", "--decide", command, "--cwd", cwd, "--mode", mode)
	if result.code != 0 {
		t.Fatalf("--decide %q exited %d, stderr: %s", command, result.code, result.stderr)
	}

	if strings.HasPrefix(result.stdout, "verdict: silent") {
		return VerdictSilent, ""
	}

	return parseDecisionOutput(t, result.stdout)
}

func pathVerdictFor(t *testing.T, home, cwd, mode, kind, target string) string {
	t.Helper()

	input, err := json.Marshal(map[string]string{"kind": kind, "path": target})
	if err != nil {
		t.Fatal(err)
	}

	verdict, _ := decideJSON(t, home, cwd, mode, string(input))

	return verdict
}

func toolVerdictFor(t *testing.T, home, cwd, mode, name string) string {
	t.Helper()

	input, err := json.Marshal(map[string]string{"kind": "tool", "name": name})
	if err != nil {
		t.Fatal(err)
	}

	verdict, _ := decideJSON(t, home, cwd, mode, string(input))

	return verdict
}

func matchesPattern(command string, rules []Rule) bool {
	for _, rule := range rules {
		if command == rule.Pattern || (rule.IsPrefix && strings.HasPrefix(command, rule.Pattern+" ")) {
			return true
		}
	}

	return false
}

func insideRoots(target string, roots []string) bool {
	target = filepath.Clean(target)

	for _, root := range roots {
		if target == root || strings.HasPrefix(target, strings.TrimSuffix(root, "/")+"/") {
			return true
		}
	}

	return false
}

func unsandboxedAwk(command string) bool {
	fields := strings.Fields(command)
	name := filepath.Base(fields[0])

	return (name == "awk" || name == "gawk") && (len(fields) < 2 || fields[1] != "--sandbox")
}

func ruleSamples(rule Rule) []string {
	if rule.IsPrefix {
		return []string{rule.Pattern, rule.Pattern + " " + probeArg}
	}

	return []string{rule.Pattern}
}

func allowSamples(set RuleSet) []sample {
	samples := []sample{}

	for _, rule := range set.Allow {
		for _, command := range ruleSamples(rule) {
			want := VerdictAllow
			if matchesPattern(command, set.Deny) || unsandboxedAwk(command) {
				want = VerdictDeny
			} else if HasForbiddenToken(strings.Fields(command)) != "" {
				want = VerdictAsk
			}

			samples = append(samples, sample{command: command, want: want})
		}
	}

	return samples
}

func denySamples(set RuleSet) []sample {
	samples := []sample{}

	for _, rule := range set.Deny {
		for _, command := range ruleSamples(rule) {
			samples = append(samples, sample{command: command, want: VerdictDeny})
		}
	}

	return samples
}

func hasCall(command string) bool {
	for _, field := range strings.Fields(command) {
		if !strings.Contains(field, "=") {
			return true
		}
	}

	return false
}

func allowedPool(set RuleSet) []string {
	pool := []string{}

	for _, candidate := range allowSamples(set) {
		if candidate.want == VerdictAllow && hasCall(candidate.command) {
			pool = append(pool, candidate.command)
		}
	}

	return pool
}

func writeRoots(cwd string, set RuleSet) []string {
	return append([]string{filepath.Clean(cwd)}, set.Directories...)
}

func expectedWrite(inside bool, mode string) string {
	if !inside || mode == ModePlan {
		return VerdictAsk
	}

	return VerdictAllow
}

func TestUserConfigRules(t *testing.T) {
	config := loadUserConfig(t)
	samples := append(allowSamples(config.set), denySamples(config.set)...)

	if len(samples) == 0 {
		t.Skip("config has no bash rules")
	}

	for _, mode := range allModes {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()

			for _, candidate := range samples {
				verdict, reason := verdictFor(t, config.home, cwd, mode, candidate.command)
				if verdict != candidate.want {
					t.Errorf("%q: verdict = %q (%s), want %q", candidate.command, verdict, reason, candidate.want)
				}
			}
		})
	}
}

func toolSample(pattern string) (string, bool) {
	if strings.ContainsAny(pattern, `[\`) {
		return "", false
	}

	return strings.NewReplacer("*", "probe", "?", "p").Replace(pattern), true
}

func TestUserConfigTools(t *testing.T) {
	config := loadUserConfig(t)

	if len(config.set.AllowTools)+len(config.set.DenyTools) == 0 {
		t.Skip("config has no tool rules")
	}

	for _, mode := range allModes {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()

			for _, pattern := range append(append([]string{}, config.set.AllowTools...), config.set.DenyTools...) {
				name, ok := toolSample(pattern)
				if !ok {
					continue
				}

				want := VerdictAllow
				if MatchesTool(name, config.set.DenyTools) {
					want = VerdictDeny
				}

				if verdict := toolVerdictFor(t, config.home, cwd, mode, name); verdict != want {
					t.Errorf("tool %q (from %q): verdict = %q, want %q", name, pattern, verdict, want)
				}
			}
		})
	}
}

type wrapper struct {
	wrap   func(string) string
	inline bool
}

var fuzzJoiners = []string{" && ", " || ", "; ", " | ", " |& ", " & ", "\n"}

var fuzzWrappers = []wrapper{
	{func(s string) string { return "( " + s + " )" }, false},
	{func(s string) string { return "{ " + s + "; }" }, false},
	{func(s string) string { return "bash -c " + shellQuote(s) }, true},
	{func(s string) string { return "sh -c " + shellQuote(s) }, true},
	{func(s string) string { return "probe_var=$( " + s + " )" }, false},
	{func(s string) string { return "for probe_f in a b; do " + s + "; done" }, false},
	{func(s string) string { return "if true; then " + s + "; fi" }, false},
	{func(s string) string { return "while false; do " + s + "; done" }, false},
	{func(s string) string { return "case probe in *) " + s + " ;; esac" }, false},
	{func(s string) string { return "{ ! { " + s + "; }; }" }, false},
	{func(s string) string { return "{ time { " + s + "; }; }" }, false},
	{func(s string) string { return "{ " + s + "; } 2>/dev/null" }, false},
	{func(s string) string { return `[ -n "$( ` + s + ` )" ]` }, false},
}

type composer struct {
	rng  *rand.Rand
	pool []string
}

func (c *composer) pick(options []string) string {
	return options[c.rng.IntN(len(options))]
}

func (c *composer) tree(depth, inline int, special string) string {
	if depth == 0 || c.rng.IntN(3) == 0 {
		if special != "" {
			return special
		}

		return c.pick(c.pool)
	}

	if c.rng.IntN(2) == 0 {
		left, right := special, ""
		if c.rng.IntN(2) == 0 {
			left, right = right, left
		}

		return c.tree(depth-1, inline, left) + c.pick(fuzzJoiners) + c.tree(depth-1, inline, right)
	}

	chosen := fuzzWrappers[c.rng.IntN(len(fuzzWrappers))]
	if chosen.inline && inline >= maxInlineDepth {
		chosen = fuzzWrappers[0]
	}

	next := inline
	if chosen.inline {
		next++
	}

	return chosen.wrap(c.tree(depth-1, next, special))
}

func (c *composer) command(special string) string {
	if special == "" {
		return c.tree(fuzzMaxDepth, 0, "")
	}

	parts := []string{c.tree(fuzzMaxDepth, 0, special), c.tree(fuzzMaxDepth, 0, "")}
	if c.rng.IntN(2) == 0 {
		parts[0], parts[1] = parts[1], parts[0]
	}

	return parts[0] + c.pick(fuzzJoiners) + parts[1]
}

type fuzzProperty struct {
	name    string
	special func(c *composer) string
	want    func(mode string) string
}

func fuzzProperties(set RuleSet, roots []string) []fuzzProperty {
	always := func(verdict string) func(string) string {
		return func(string) string { return verdict }
	}

	properties := []fuzzProperty{
		{"allowed only", func(*composer) string { return "" }, always(VerdictAllow)},
		{
			"unknown command", func(*composer) string { return "agent-permissions-probe-unknown " + probeArg },
			always(VerdictAsk),
		},
		{"dynamic command", func(*composer) string { return "$probe_cmd " + probeArg }, always(VerdictAsk)},
		{"eval", func(*composer) string { return "eval " + probeArg }, always(VerdictAsk)},
		{
			"write inside allowed directory",
			func(c *composer) string {
				return c.pick(c.pool) + " > " + shellQuote(filepath.Join(c.pick(roots), probeFile))
			},
			func(mode string) string { return expectedWrite(true, mode) },
		},
	}

	if !insideRoots(probeOutside, roots) {
		properties = append(properties, fuzzProperty{
			"write outside allowed directories",
			func(c *composer) string { return c.pick(c.pool) + " > " + probeOutside },
			always(VerdictAsk),
		})
	}

	if denies := denySamples(set); len(denies) > 0 {
		properties = append(properties, fuzzProperty{
			"denied command",
			func(c *composer) string { return denies[c.rng.IntN(len(denies))].command },
			always(VerdictDeny),
		})
	}

	return properties
}

func TestUserConfigFuzzChains(t *testing.T) {
	config := loadUserConfig(t)

	pool := allowedPool(config.set)
	if len(pool) == 0 {
		t.Skip("config has no allow rules that auto-approve on their own")
	}

	for _, mode := range allModes {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			roots := writeRoots(cwd, config.set)

			for _, property := range fuzzProperties(config.set, roots) {
				c := &composer{rng: rand.New(rand.NewPCG(fuzzSeed, uint64(len(property.name)))), pool: pool}
				want := property.want(mode)

				for round := range fuzzRounds {
					command := c.command(property.special(c))

					verdict, reason := verdictFor(t, config.home, cwd, mode, command)
					if verdict != want {
						t.Errorf("%s, round %d:\n%s\nverdict = %q (%s), want %q",
							property.name, round, command, verdict, reason, want)
					}
				}
			}
		})
	}
}

func pickWriter(pool []string) string {
	for _, command := range pool {
		if strings.HasPrefix(command, "echo ") {
			return command
		}
	}

	return pool[0]
}

func writeForms(writer, target string) []string {
	quoted := shellQuote(target)

	return []string{
		writer + " > " + quoted,
		writer + " >> " + quoted,
		writer + " &> " + quoted,
		writer + " 2> " + quoted,
		writer + " <<'EOF' > " + quoted + "\nprobe\nEOF",
		writer + " && " + writer + " > " + quoted,
		"bash -c " + shellQuote(writer+" > "+quoted),
	}
}

func tildeTargets(config userConfig) []string {
	targets := []string{}

	for _, entry := range config.rawDirs {
		entry = strings.TrimSuffix(strings.TrimSuffix(entry, "/**"), "/*")
		rest, ok := strings.CutPrefix(entry, "~/")
		if !ok {
			continue
		}

		if info, err := os.Stat(filepath.Join(config.home, rest)); err == nil && info.IsDir() {
			targets = append(targets, "~/"+shellQuote(path.Join(rest, probeFile)))
		}
	}

	return targets
}

func TestUserConfigWrites(t *testing.T) {
	config := loadUserConfig(t)

	pool := allowedPool(config.set)
	if len(pool) == 0 {
		t.Skip("config has no allow rules that auto-approve on their own")
	}

	writer := pickWriter(pool)

	for _, mode := range allModes {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			cwd := t.TempDir()
			roots := writeRoots(cwd, config.set)

			check := func(command string, want string) {
				verdict, reason := verdictFor(t, config.home, cwd, mode, command)
				if verdict != want {
					t.Errorf("%q: verdict = %q (%s), want %q", command, verdict, reason, want)
				}
			}

			for _, root := range roots {
				targets := []string{
					filepath.Join(root, probeFile),
					root + "/probe-sub/../" + probeFile,
					filepath.Join(root, "agent-permissions-probe-missing", probeFile),
					root + "-agent-permissions-probe-sibling/" + probeFile,
					root + "/../agent-permissions-probe-parent/" + probeFile,
				}

				for _, target := range targets {
					inside := insideRoots(target, roots)
					for _, command := range writeForms(writer, target) {
						check(command, expectedWrite(inside, mode))
					}

					readWant, writeWant := VerdictSilent, VerdictSilent
					if inside {
						readWant = VerdictAllow
						if mode == ModeEdit {
							writeWant = VerdictAllow
						}
					}

					if verdict := pathVerdictFor(t, config.home, cwd, mode, "read", target); verdict != readWant {
						t.Errorf("read %q: verdict = %q, want %q", target, verdict, readWant)
					}
					if verdict := pathVerdictFor(t, config.home, cwd, mode, "write", target); verdict != writeWant {
						t.Errorf("write %q: verdict = %q, want %q", target, verdict, writeWant)
					}
				}

				cd := "cd " + root
				if matchesPattern(cd, config.set.Allow) && !matchesPattern(cd, config.set.Deny) {
					check("cd "+shellQuote(root)+" && "+writer+" > "+probeFile, expectedWrite(true, mode))
				}
			}

			for _, target := range tildeTargets(config) {
				check(writer+" > "+target, expectedWrite(true, mode))
			}

			if !insideRoots(probeOutside, roots) {
				for _, command := range writeForms(writer, probeOutside) {
					check(command, VerdictAsk)
				}
			}
		})
	}
}

func TestEmptyConfigIsGraceful(t *testing.T) {
	configs := map[string]string{
		"missing file": "",
		"empty object": "{}",
		"empty lists":  `{"directories":[],"allow":{"bash":[],"tools":[]},"deny":{"bash":[],"tools":[]}}`,
		"null lists":   `{"directories":null,"allow":null,"deny":null}`,
	}

	for name, content := range configs {
		for _, mode := range allModes {
			t.Run(name+"/"+mode, func(t *testing.T) {
				home := t.TempDir()
				cwd := filepath.Join(home, "work")
				if err := os.MkdirAll(cwd, 0o755); err != nil {
					t.Fatal(err)
				}

				if content != "" {
					if err := os.MkdirAll(filepath.Dir(ConfigPath(home)), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(ConfigPath(home), []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}

				bash := []sample{
					{"ls", VerdictSilent},
					{"python x", VerdictSilent},
					{"echo hi > notes.txt", VerdictSilent},
					{"ls && git status", VerdictAsk},
				}
				for _, candidate := range bash {
					if verdict, reason := verdictFor(t, home, cwd, mode, candidate.command); verdict != candidate.want {
						t.Errorf("%q: verdict = %q (%s), want %q", candidate.command, verdict, reason, candidate.want)
					}
				}

				if verdict := toolVerdictFor(t, home, cwd, mode, "WebSearch"); verdict != VerdictSilent {
					t.Errorf("tool: verdict = %q, want silent", verdict)
				}

				if verdict := pathVerdictFor(t, home, cwd, mode, "read", "notes.txt"); verdict != VerdictAllow {
					t.Errorf("read in cwd: verdict = %q, want allow", verdict)
				}

				writeWant := VerdictSilent
				if mode == ModeEdit {
					writeWant = VerdictAllow
				}
				if verdict := pathVerdictFor(t, home, cwd, mode, "write", "notes.txt"); verdict != writeWant {
					t.Errorf("write in cwd: verdict = %q, want %q", verdict, writeWant)
				}
			})
		}
	}
}
