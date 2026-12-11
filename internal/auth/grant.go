package auth

import "strings"

// Covers reports whether a grant pattern authorizes name. Wildcards match
// exactly one DNS label and never the zone apex. Patterns are case-insensitive.
func Covers(pattern, name string) bool {
	pattern = strings.ToLower(strings.TrimSuffix(pattern, "."))
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	if pattern == name {
		return true
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:] // ".example.com"
		if !strings.HasSuffix(name, suffix) {
			return false
		}
		label := strings.TrimSuffix(name, suffix)
		return label != "" && !strings.Contains(label, ".")
	}
	return false
}

// Authorized reports whether every certificate name is covered by at least one
// grant.
func Authorized(grants []string, names []string) bool {
	for _, name := range names {
		covered := false
		for _, grant := range grants {
			if Covers(grant, name) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}
