// Copyright Contributors to the kubeadp project

package server

import "testing"

func TestLogSafePath(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain api path is untouched", "/api/v1/namespaces/default/jobs", "/api/v1/namespaces/default/jobs"},
		{"share root token redacted", "/s/abc123token", "/s/[redacted]"},
		{"share page subpath redacted", "/s/abc123token/", "/s/[redacted]/"},
		{"share info subpath redacted", "/s/abc123token/info", "/s/[redacted]/info"},
		{"share terminal subpath redacted", "/s/abc123token/terminal", "/s/[redacted]/terminal"},
		{"path that merely starts with /s/ a segment", "/system/logs", "/system/logs"},
		{"slash-s prefix is not a share link", "/s", "/s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := logSafePath(tc.in); got != tc.want {
				t.Fatalf("logSafePath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
