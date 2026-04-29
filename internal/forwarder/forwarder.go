// Package forwarder fans an incoming webhook out to every matching rule.
//
// Each delivery is independent and runs in its own goroutine; the function
// blocks until all targets have responded (or timed out). For every target we
// call store.RecordDelivery so the dashboard counters stay current, and we
// optionally push a single BufferEntry capturing this fan-out cycle.
// Failed deliveries are persisted via store.AddFailed for later replay.
package forwarder

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"hookcast/internal/hmacsig"
	"hookcast/internal/store"
)

// Timeout bounds each individual target HTTP request.
var Timeout = 5 * time.Second

const maxBody = int64(1 << 20)

// Incoming carries the data we need to fan out. The Source has already been
// resolved by the handler from the inbound URL token.
type Incoming struct {
	Source     store.Source
	ReceivedAt time.Time
	Method     string
	Headers    http.Header
	Payload    []byte
}

// Forward dispatches in parallel to every rule under inc.Source.ID. Returns
// the per-target results so the handler can decide what HTTP status to return
// to the original caller.
func Forward(s *store.Store, inc *Incoming) []store.DeliveryRecord {
	rules := s.RulesForSource(inc.Source.ID)
	if len(rules) == 0 {
		log.Printf("warn: no forwarding rules for source %q (%s)", inc.Source.Name, inc.Source.ID)
		if s.BufferEnabled() {
			s.PushBuffer(inc.Source.ID, store.BufferEntry{
				ReceivedAt: inc.ReceivedAt,
				Method:     inc.Method,
				Headers:    inc.Headers,
				Payload:    inc.Payload,
			})
		}
		return nil
	}

	results := make([]store.DeliveryRecord, len(rules))
	var wg sync.WaitGroup
	for i, rule := range rules {
		wg.Add(1)
		go func(idx int, r store.Rule) {
			defer wg.Done()
			results[idx] = deliverOne(r, inc)
		}(i, rule)
	}
	wg.Wait()

	for i, rule := range rules {
		ok := results[i].Error == "" && results[i].Status >= 200 && results[i].Status < 400
		s.RecordDelivery(inc.Source.ID, rule.ID, rule.Target, ok, results[i].Status)
		if !ok {
			s.AddFailed(store.FailedDelivery{
				SourceID:   inc.Source.ID,
				RuleID:     rule.ID,
				Target:     rule.Target,
				Method:     inc.Method,
				Headers:    inc.Headers.Clone(),
				Payload:    inc.Payload,
				FailedAt:   inc.ReceivedAt,
				Error:      failureMessage(results[i]),
				StatusCode: results[i].Status,
				Attempts:   1,
			})
		}
	}

	if s.BufferEnabled() {
		s.PushBuffer(inc.Source.ID, store.BufferEntry{
			ReceivedAt: inc.ReceivedAt,
			Method:     inc.Method,
			Headers:    inc.Headers,
			Payload:    inc.Payload,
			Deliveries: results,
		})
	}
	return results
}

// Replay re-attempts a single previously-failed delivery. It records the
// outcome in stats and returns the result so the handler can decide whether
// to auto-dismiss or update the failure record.
func Replay(s *store.Store, fd store.FailedDelivery) store.DeliveryRecord {
	rule, ok := s.Rule(fd.RuleID)
	if !ok {
		return store.DeliveryRecord{
			RuleID: fd.RuleID,
			Target: fd.Target,
			Error:  "rule no longer exists",
		}
	}
	// Best-effort source name lookup for logging.
	src, _ := s.Source(fd.SourceID)
	inc := &Incoming{
		Source:     src,
		ReceivedAt: fd.FailedAt,
		Method:     fd.Method,
		Headers:    fd.Headers,
		Payload:    fd.Payload,
	}
	result := deliverOne(rule, inc)
	ok2 := result.Error == "" && result.Status >= 200 && result.Status < 400
	s.RecordDelivery(fd.SourceID, rule.ID, rule.Target, ok2, result.Status)
	return result
}

func deliverOne(rule store.Rule, inc *Incoming) store.DeliveryRecord {
	res := store.DeliveryRecord{RuleID: rule.ID, Target: rule.Target}

	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()

	method := inc.Method
	if method == "" {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, rule.Target, bytes.NewReader(inc.Payload))
	if err != nil {
		res.Error = err.Error()
		return res
	}

	if ct := inc.Headers.Get("Content-Type"); ct != "" {
		req.Header.Set("Content-Type", ct)
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	if rule.OutgoingSecret != "" {
		req.Header.Set(hmacsig.OutgoingHeader, hmacsig.SignHeader(rule.OutgoingSecret, inc.Payload, time.Now()))
	}

	client := &http.Client{Timeout: Timeout}
	resp, err := client.Do(req)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer resp.Body.Close()

	res.Status = resp.StatusCode

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))

	if resp.StatusCode >= 400 {
		log.Printf("forward %s -> %s: status %d", inc.Source.Name, rule.Target, resp.StatusCode)
	} else {
		log.Printf("forward %s -> %s: ok (%d)", inc.Source.Name, rule.Target, resp.StatusCode)
	}
	return res
}

func failureMessage(r store.DeliveryRecord) string {
	if r.Error != "" {
		return r.Error
	}
	if r.Status != 0 {
		return fmt.Sprintf("HTTP %d", r.Status)
	}
	return "unknown error"
}
