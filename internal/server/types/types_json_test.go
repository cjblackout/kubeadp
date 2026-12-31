// Copyright Contributors to the kubeadp project

package types

import (
	"encoding/json"
	"testing"
)

func TestAliasedTypesJSONByteForByte(t *testing.T) {
	ttl := int32(3600)
	maxJobs := int32(10)

	cases := []struct {
		name string
		val  any
		want string
	}{
		{
			name: "AgentReference",
			val:  AgentReference{Name: "dev-agent"},
			want: `{"name":"dev-agent"}`,
		},
		{
			name: "CleanupConfig",
			val:  CleanupConfig{TTLSecondsAfterFinished: &ttl, MaxRetainedJobs: &maxJobs},
			want: `{"ttlSecondsAfterFinished":3600,"maxRetainedJobs":10}`,
		},
		{
			name: "ProxyConfigInfo",
			val:  ProxyConfigInfo{HttpProxy: "http://proxy:8080", HttpsProxy: "https://proxy:8443", NoProxy: "localhost"},
			want: `{"httpProxy":"http://proxy:8080","httpsProxy":"https://proxy:8443","noProxy":"localhost"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(tc.val)
			if err != nil {
				t.Fatalf("json.Marshal(%s): %v", tc.name, err)
			}
			if string(got) != tc.want {
				t.Fatalf("%s JSON mismatch:\n got: %s\nwant: %s", tc.name, string(got), tc.want)
			}
		})
	}
}
