// Copyright Contributors to the kubeadp project

package kubeadp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// TestLogPlanePortionWalksABoundPortion proves that a caller reading a log in
// bounded portions follows the worker's next-offset and has-more headers to
// walk the whole log without ever receiving it in a single read.
func TestLogPlanePortionWalksABoundPortion(t *testing.T) {
	log := "one\ntwo\nthree\nfour\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.ParseUint(r.URL.Query().Get("offset"), 10, 64)
		limit, _ := strconv.ParseUint(r.URL.Query().Get("limit"), 10, 64)
		if offset > uint64(len(log)) {
			offset = uint64(len(log))
		}
		end := uint64(len(log))
		if limit > 0 && offset+limit < end {
			end = offset + limit
		}
		// Cut at a full line.
		chunk := log[offset:end]
		upTo := len(chunk)
		for i := len(chunk) - 1; i >= 0; i-- {
			if chunk[i] == '\n' {
				upTo = i + 1
				break
			}
		}
		chunk = chunk[:upTo]
		next := offset + uint64(len(chunk))
		hasMore := next < uint64(len(log))
		w.Header().Set("Agent-Run-Log-Offset", strconv.FormatUint(next, 10))
		if hasMore {
			w.Header().Set("Agent-Run-Log-Has-More", "true")
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(chunk))
	}))
	defer server.Close()

	c, err := kubeadp.New(server.URL, "")
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}

	var got string
	offset := uint64(0)
	for {
		chunk, next, hasMore, err := c.LogPlanePortion(context.Background(), "job-1", offset, "", 6)
		if err != nil {
			t.Fatalf("LogPlanePortion() failed: %v", err)
		}
		got += chunk
		if !hasMore || next <= offset {
			break
		}
		offset = next
	}
	if got != log {
		t.Fatalf("walked log = %q, want %q", got, log)
	}
}

// TestTranscriptPortionDecodesHasMore proves the JSON transcript portion
// surfaces the worker's has_more field alongside entries and the next offset.
func TestTranscriptPortionDecodesHasMore(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"entries":[{"kind":"assistant","plane":"data","text":"hi"}],"offset":10,"has_more":true}`))
	}))
	defer server.Close()

	c, err := kubeadp.New(server.URL, "")
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	entries, next, hasMore, err := c.TranscriptPortion(context.Background(), "job-1", 0, kubeadp.DefaultLogLimit)
	if err != nil {
		t.Fatalf("TranscriptPortion() failed: %v", err)
	}
	if string(entries) != `[{"kind":"assistant","plane":"data","text":"hi"}]` {
		t.Errorf("entries = %s", entries)
	}
	if next != 10 {
		t.Errorf("next = %d, want 10", next)
	}
	if !hasMore {
		t.Errorf("hasMore = false, want true")
	}
}

// TestLogPortionClampsToDefault proves LogPortion forwards the byte limit to
// the worker as the limit query parameter.
func TestLogPortionSendsLimitQuery(t *testing.T) {
	var seenLimit string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenLimit = r.URL.Query().Get("limit")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello\n"))
	}))
	defer server.Close()

	c, err := kubeadp.New(server.URL, "")
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	if _, _, _, err := c.LogPortion(context.Background(), "job-1", 0, kubeadp.DefaultLogLimit); err != nil {
		t.Fatalf("LogPortion() failed: %v", err)
	}
	if seenLimit != strconv.Itoa(kubeadp.DefaultLogLimit) {
		t.Errorf("limit query = %q, want %d", seenLimit, kubeadp.DefaultLogLimit)
	}
}
