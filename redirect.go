package main

import (
	"os/user"
	"path/filepath"
	"strings"
)

type Redirect struct {
	Target   string
	Resolved string
	Allowed  bool
}

func ResolvePath(target string, cwd string, home string) string {
	if target == "~" {
		return home
	}
	if strings.HasPrefix(target, "~/") {
		return filepath.Join(home, target[2:])
	}
	if strings.HasPrefix(target, "~") {
		name := target[1:]
		if slash := strings.Index(name, "/"); slash >= 0 {
			name = name[:slash]
		}
		if user, err := user.Lookup(name); err == nil && name != "" {
			return filepath.Join(user.HomeDir, target[1+len(name):])
		}
		// Unknown user: keep the literal path so it can never be inside an
		// allowed root — writes ask, reads stay silent instead of resolving
		// relative to the cwd like bash would not.
		return filepath.Clean(target)
	}

	if !filepath.IsAbs(target) {
		return filepath.Join(cwd, target)
	}

	return filepath.Clean(target)
}

func WriteRoots(cwd string, home string, directories []string) []string {
	roots := []string{filepath.Clean(cwd)}

	for _, directory := range directories {
		roots = append(roots, ResolvePath(directory, cwd, home))
	}

	return roots
}

func IsInsideRoots(resolved string, roots []string) bool {
	for _, root := range roots {
		prefix := strings.TrimSuffix(root, string(filepath.Separator)) + string(filepath.Separator)
		if resolved == root || strings.HasPrefix(resolved, prefix) {
			return true
		}
	}

	return false
}

// CheckWrites resolves each write target against the tracked directory — the
// current working directory, possibly moved by an earlier cd — so relative
// targets do not get checked against a stale cwd.
func CheckWrites(
	writes []WriteTarget, directory string, home string, roots []string, mode string,
) []Redirect {
	redirects := []Redirect{}

	for _, write := range writes {
		if !write.Static {
			redirects = append(redirects, Redirect{Target: write.Target, Resolved: "(computed at runtime)"})
			continue
		}

		resolved := ResolvePath(write.Target, directory, home)
		allowed := resolved == "/dev/null" || (mode != ModePlan && IsInsideRoots(resolved, roots))

		redirects = append(
			redirects, Redirect{Target: write.Target, Resolved: resolved, Allowed: allowed},
		)
	}

	return redirects
}
