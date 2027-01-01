// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"encoding/json"
	"testing"
)

// The worker's status route reports the job's held messages (queued since the
// last turn) and the deliveries that reached a new turn, so the operator can
// mirror them onto the Job. Both fields must survive every decode path the
// client uses: the {job:{...}} wrapper the status route returns, the flat
// shape, and absence (the fields stay nil, not empty slices).
func TestJobDecodeMessageBookkeeping(t *testing.T) {
	const (
		wantQueuedID    = "msg-a1b2c3"
		wantDelivered   = "resume"
		wantQueuedAt    = int64(1798761600)
		wantDeliveredAt = int64(1798761590)
	)
	msgs := `"queued_messages":[{"message_id":"` + wantQueuedID + `","queued_at":1798761600}],"delivered_messages":[{"channel":"` + wantDelivered + `","at":1798761590}]`

	cases := []struct {
		name       string
		raw        string
		wantQueued int
		wantDeliv  int
	}{
		{
			name:       "wrapper shape carries both",
			raw:        `{"job":{"job_id":"j1","status":"interrupted",` + msgs + `}}`,
			wantQueued: 1,
			wantDeliv:  1,
		},
		{
			name:       "flat shape carries both",
			raw:        `{"job_id":"j1","status":"interrupted",` + msgs + `}`,
			wantQueued: 1,
			wantDeliv:  1,
		},
		{
			name:       "absent stays nil",
			raw:        `{"job":{"job_id":"j1","status":"running"}}`,
			wantQueued: 0,
			wantDeliv:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got Job
			if err := json.Unmarshal([]byte(tc.raw), &got); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if got.JobID != "j1" {
				t.Fatalf("JobID = %q, want j1", got.JobID)
			}
			if len(got.QueuedMessages) != tc.wantQueued {
				t.Fatalf("QueuedMessages = %+v, want %d entries", got.QueuedMessages, tc.wantQueued)
			}
			if len(got.DeliveredMessages) != tc.wantDeliv {
				t.Fatalf("DeliveredMessages = %+v, want %d entries", got.DeliveredMessages, tc.wantDeliv)
			}
			if tc.wantQueued > 0 {
				q := got.QueuedMessages[0]
				if q.MessageID != wantQueuedID || q.QueuedAt != wantQueuedAt {
					t.Errorf("queued[0] = %+v, want {MessageID:%s QueuedAt:%d}", q, wantQueuedID, wantQueuedAt)
				}
			}
			if tc.wantDeliv > 0 {
				d := got.DeliveredMessages[0]
				if d.Channel != wantDelivered || d.At != wantDeliveredAt {
					t.Errorf("delivered[0] = %+v, want {Channel:%s At:%d}", d, wantDelivered, wantDeliveredAt)
				}
			}
		})
	}
}
