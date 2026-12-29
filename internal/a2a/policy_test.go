// Copyright Contributors to the kubeadp project

package a2a

import (
	"strings"
	"testing"
)

func TestEvalWhenSingleOperatorErrors(t *testing.T) {
	cases := []struct {
		name    string
		expr    string
		wantSub string
	}{
		{"single equals", `sender.team = "x"`, "single '='"},
		{"single equals at end", `sender.team =`, "single '='"},
		{"single ampersand", `sender.team == "a" & sender.team == "b"`, "single '&'"},
		{"single ampersand at end", `sender.team == "a" &`, "single '&'"},
		{"single pipe", `sender.team == "a" | sender.team == "b"`, "single '|'"},
		{"single pipe at end", `sender.team == "a" |`, "single '|"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := EvalWhen(tc.expr, Principal{}, Principal{}, RequestContext{})
			if err == nil {
				t.Fatalf("EvalWhen(%q) = nil error, want an error", tc.expr)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("EvalWhen(%q) error = %q, want it to contain %q", tc.expr, err.Error(), tc.wantSub)
			}
		})
	}
}

func TestEvalWhenSingleOperatorTokensStillValid(t *testing.T) {
	cases := []struct {
		name string
		expr string
		want bool
	}{
		{"unary not", `!false`, true},
		{"less than", `request.hop < 3`, true},
		{"greater than", `request.hop > 0`, true},
		{"not equal", `sender.team != "x"`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EvalWhen(tc.expr, Principal{}, Principal{}, RequestContext{Hop: 1})
			if err != nil {
				t.Fatalf("EvalWhen(%q) error = %v", tc.expr, err)
			}
			if got != tc.want {
				t.Fatalf("EvalWhen(%q) = %v, want %v", tc.expr, got, tc.want)
			}
		})
	}
}
