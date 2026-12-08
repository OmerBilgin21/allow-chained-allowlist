package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type Rule struct {
	Pattern  string
	IsPrefix bool
}

type IgnoredEntry struct {
	Entry  string
	Reason string
}

type RuleSet struct {
	Allow       []Rule
	Deny        []Rule
	AllowTools  []string
	DenyTools   []string
	Directories []string
	Ignored     []IgnoredEntry
	GitWrapper  string
}

type permissionList struct {
	Bash  []string `json:"bash"`
	Tools []string `json:"tools"`
}

type configFile struct {
	Directories []string       `json:"directories"`
	Allow       permissionList `json:"allow"`
	Deny        permissionList `json:"deny"`
}

func ConfigPath(home string) string {
	return filepath.Join(home, ".config", "agent-permissions", "config.json")
}

func LoadConfig(home string, gitWrapper string) (RuleSet, error) {
	configPath := ConfigPath(home)

	data, err := os.ReadFile(configPath)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
			return RuleSet{}, err
		}

		data = []byte("{}\n")
		if err := os.WriteFile(configPath, data, 0o644); err != nil {
			return RuleSet{}, err
		}
	} else if err != nil {
		return RuleSet{}, err
	}

	set, err := ParseConfig(data, home)
	if err != nil {
		return RuleSet{}, err
	}

	set.GitWrapper = gitWrapper

	return set, nil
}

func ParseConfig(data []byte, home string) (RuleSet, error) {
	config := configFile{}
	if err := json.Unmarshal(data, &config); err != nil {
		return RuleSet{}, err
	}

	set := RuleSet{
		AllowTools:  config.Allow.Tools,
		DenyTools:   config.Deny.Tools,
		Directories: existingDirectories(config.Directories, home),
	}

	allow, ignoredAllow := collectRules(config.Allow.Bash)
	deny, ignoredDeny := collectRules(config.Deny.Bash)

	set.Allow = allow
	set.Deny = deny
	set.Ignored = ignoredAllow
	set.Ignored = append(set.Ignored, ignoredDeny...)

	return set, nil
}

func existingDirectories(entries []string, home string) []string {
	directories := []string{}

	for _, entry := range entries {
		entry = strings.TrimSuffix(strings.TrimSuffix(entry, "/**"), "/*")
		resolved := ResolvePath(entry, home, home)

		if info, err := os.Stat(resolved); err == nil && info.IsDir() {
			directories = append(directories, resolved)
		}
	}

	return directories
}

func collectRules(entries []string) ([]Rule, []IgnoredEntry) {
	rules := []Rule{}
	ignored := []IgnoredEntry{}

	for _, entry := range entries {
		rule, reason := parseRule(entry)
		if reason != "" {
			ignored = append(ignored, IgnoredEntry{Entry: entry, Reason: reason})
			continue
		}

		rules = append(rules, rule)
	}

	return rules, ignored
}

func parseRule(entry string) (Rule, string) {
	body := strings.TrimSpace(entry)
	if body == "" {
		return Rule{}, "empty rule body"
	}

	for _, suffix := range []string{":*", " *"} {
		if !strings.HasSuffix(body, suffix) {
			continue
		}

		pattern := strings.TrimSpace(strings.TrimSuffix(body, suffix))
		if pattern == "" {
			return Rule{}, "empty rule body"
		}

		return Rule{Pattern: pattern, IsPrefix: true}, ""
	}

	return Rule{Pattern: body, IsPrefix: false}, ""
}

func MatchesTool(name string, patterns []string) bool {
	for _, pattern := range patterns {
		if matched, err := path.Match(pattern, name); err == nil && matched {
			return true
		}
	}

	return false
}
