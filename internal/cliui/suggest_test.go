package cliui

import (
	"reflect"
	"testing"
)

func TestSuggest(t *testing.T) {
	commands := []string{
		"alert-test", "backup", "doctor", "drill", "help", "migrate",
		"restore", "restore-drill", "verify", "version", "run",
	}
	tests := []struct {
		input string
		want  []string
	}{
		{input: "verfy", want: []string{"verify"}},
		{input: "bakup", want: []string{"backup"}},
		{input: "restor", want: []string{"restore", "restore-drill"}},
		{input: "dril", want: []string{"drill"}},
		{input: "rnu", want: []string{"run"}},
		{input: "docotr", want: []string{"doctor"}},
		{input: "zzzzzz", want: nil},
	}
	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			got := Suggest(test.input, commands)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("Suggest(%q) = %v, want %v", test.input, got, test.want)
			}
		})
	}
}

func TestSuggestEmptyInput(t *testing.T) {
	if got := Suggest("  ", []string{"backup"}); got != nil {
		t.Fatalf("Suggest(empty) = %v, want nil", got)
	}
}

func TestLevenshtein(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"", "", 0},
		{"a", "", 1},
		{"", "abc", 3},
		{"kitten", "sitting", 3},
		{"verify", "verify", 0},
		{"verify", "verfy", 1},
	}
	for _, test := range tests {
		if got := levenshtein(test.a, test.b); got != test.want {
			t.Errorf("levenshtein(%q, %q) = %d, want %d", test.a, test.b, got, test.want)
		}
	}
}
