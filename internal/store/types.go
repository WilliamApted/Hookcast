package store

import (
	"net/http"
	"time"
)

// Project is a logical grouping of sources. Single-admin app: projects exist
// purely for organisation, not access control.
type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Source is a named webhook source within a project. The Token is the
// random URL-safe string that appears in the public ingestion URL
// (POST /hook/{token}); rotate it via Store.RotateSourceToken. Verify config
// is source-scoped because the inbound payload arrives once and then fans out
// to every rule under the source.
type Source struct {
	ID               string    `json:"id"`
	ProjectID        string    `json:"project_id"`
	Name             string    `json:"name"`
	Token            string    `json:"token"`
	VerifySecret     string    `json:"verify_secret,omitempty"`
	VerifyHeader     string    `json:"verify_header,omitempty"`
	ToleranceSeconds int       `json:"tolerance_seconds,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// Rule is a single forwarding target under a source. Multiple rules per source
// = fan-out. Outbound HMAC signing is per-rule so different consumers can use
// different secrets.
type Rule struct {
	ID             string `json:"id"`
	SourceID       string `json:"source_id"`
	Target         string `json:"target"`
	OutgoingSecret string `json:"outgoing_secret,omitempty"`
}

// SourceStats lives on disk keyed by source ID (not name) so renames don't
// reset counters.
type SourceStats struct {
	Received     uint64                 `json:"received"`
	LastReceived time.Time              `json:"last_received,omitempty"`
	Targets      map[string]*TargetStat `json:"targets"` // keyed by rule ID
}

type TargetStat struct {
	URL        string    `json:"url"`
	Success    uint64    `json:"success"`
	Failed     uint64    `json:"failed"`
	LastAt     time.Time `json:"last_at,omitempty"`
	LastStatus int       `json:"last_status,omitempty"`
}

// SourceSummary is the read-only view rendered to the UI.
type SourceSummary struct {
	Source       Source
	Received     uint64
	LastReceived time.Time
	Targets      []TargetSummary
}

type TargetSummary struct {
	RuleID     string
	URL        string
	Success    uint64
	Failed     uint64
	LastAt     time.Time
	LastStatus int
}

// FailedDelivery holds a webhook delivery that could not be completed.
// Persisted to failed.json so it survives restarts and can be manually replayed.
type FailedDelivery struct {
	ID         string      `json:"id"`
	SourceID   string      `json:"source_id"`
	RuleID     string      `json:"rule_id"`
	Target     string      `json:"target"`
	Method     string      `json:"method"`
	Headers    http.Header `json:"headers"`
	Payload    []byte      `json:"payload"`
	FailedAt   time.Time   `json:"failed_at"`
	Error      string      `json:"error,omitempty"`
	StatusCode int         `json:"status_code,omitempty"`
	Attempts   int         `json:"attempts"`
}

// BufferEntry is a single entry in the in-memory ring buffer. NOT persisted.
type BufferEntry struct {
	ReceivedAt time.Time
	Method     string
	Headers    http.Header
	Payload    []byte
	Deliveries []DeliveryRecord
}

// DeliveryRecord is the per-target outcome attached to a buffer entry.
type DeliveryRecord struct {
	RuleID string
	Target string
	Status int
	Error  string
}

// Status returns "delivered", "failed", "partial", or "skipped" for the
// fan-out cycle this entry represents.
func (e BufferEntry) Status() string {
	if len(e.Deliveries) == 0 {
		return "skipped"
	}
	ok, fail := 0, 0
	for _, d := range e.Deliveries {
		if d.Error == "" && d.Status >= 200 && d.Status < 400 {
			ok++
		} else {
			fail++
		}
	}
	switch {
	case ok > 0 && fail == 0:
		return "delivered"
	case fail > 0 && ok == 0:
		return "failed"
	default:
		return "partial"
	}
}
