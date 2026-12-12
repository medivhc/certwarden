package cliui

import (
	"sort"
	"strings"
)

// Suggest returns close command names for a mistyped command. It is used to
// turn a dead end such as "warden-server verfy" into an actionable hint.
func Suggest(input string, candidates []string) []string {
	input = strings.ToLower(strings.TrimSpace(input))
	if input == "" {
		return nil
	}
	type match struct {
		name     string
		distance int
	}
	var matches []match
	for _, candidate := range candidates {
		name := strings.ToLower(candidate)
		if name == input {
			continue
		}
		distance := levenshtein(input, name)
		limit := (len(input) + 2) / 4
		if limit < 2 && len(input) >= 3 {
			limit = 2
		}
		if limit < 1 {
			limit = 1
		}
		if len(name) < len(input) {
			limit = (len(name) + 2) / 4
			if limit < 1 {
				limit = 1
			}
		}
		if distance <= limit || strings.HasPrefix(name, input) || strings.HasPrefix(input, name) {
			matches = append(matches, match{name: candidate, distance: distance})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].distance != matches[j].distance {
			return matches[i].distance < matches[j].distance
		}
		return matches[i].name < matches[j].name
	})
	const maxSuggestions = 3
	if len(matches) > maxSuggestions {
		matches = matches[:maxSuggestions]
	}
	if len(matches) == 0 {
		return nil
	}
	suggestions := make([]string, 0, len(matches))
	for _, match := range matches {
		suggestions = append(suggestions, match.name)
	}
	return suggestions
}

// levenshtein computes the edit distance between two lowercase strings.
func levenshtein(a, b string) int {
	ar := []rune(a)
	br := []rune(b)
	if len(ar) == 0 {
		return len(br)
	}
	if len(br) == 0 {
		return len(ar)
	}
	previous := make([]int, len(br)+1)
	current := make([]int, len(br)+1)
	for j := 0; j <= len(br); j++ {
		previous[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		current[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			current[j] = minInt(
				current[j-1]+1,
				previous[j]+1,
				previous[j-1]+cost,
			)
		}
		previous, current = current, previous
	}
	return previous[len(br)]
}

func minInt(values ...int) int {
	minimum := values[0]
	for _, value := range values[1:] {
		if value < minimum {
			minimum = value
		}
	}
	return minimum
}
