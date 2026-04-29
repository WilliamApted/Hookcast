package handler

import (
	"io"
	"net/http"
	"time"

	"hookcast/internal/forwarder"
	"hookcast/internal/hmacsig"
)

const maxHookBody = int64(1 << 20) // 1 MiB

// ReceiveHook is the public ingress for incoming webhooks. URL: /hook/{token}.
//
// The {token} segment is the random URL-safe string generated for the source —
// it's what makes the endpoint un-guessable. The Source's *name* is never part
// of the URL.
//
// We deliberately do NOT persist the payload. We only:
//  1. resolve the token to a Source (404 otherwise),
//  2. (optionally) verify the source's HMAC signature,
//  3. record a +1 receive counter,
//  4. fan out to every rule under that source in parallel,
//  5. (optionally) push the request into the in-memory ring buffer.
func (a *App) ReceiveHook(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	source, ok := a.Store.SourceByToken(token)
	if !ok {
		// Don't leak whether a token used to be valid.
		http.NotFound(w, r)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxHookBody))
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	if source.VerifySecret != "" {
		hdr := source.VerifyHeader
		if hdr == "" {
			hdr = hmacsig.DefaultIncomingHeader
		}
		tol := time.Duration(source.ToleranceSeconds) * time.Second
		if source.ToleranceSeconds <= 0 {
			tol = time.Duration(hmacsig.DefaultToleranceSeconds) * time.Second
		}
		sig := r.Header.Get(hdr)
		if sig == "" {
			http.Error(w, "missing signature header "+hdr, http.StatusUnauthorized)
			return
		}
		if err := hmacsig.VerifyHeader(source.VerifySecret, sig, body, time.Now(), tol); err != nil {
			http.Error(w, "signature verification failed: "+err.Error(), http.StatusUnauthorized)
			return
		}
	}

	a.Store.RecordReceive(source.ID)

	results := forwarder.Forward(a.Store, &forwarder.Incoming{
		Source:     source,
		ReceivedAt: time.Now().UTC(),
		Method:     r.Method,
		Headers:    r.Header.Clone(),
		Payload:    body,
	})

	switch {
	case len(results) == 0:
		w.Header().Set("X-Forwarded-To", "0")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("no forwarding rules for this source\n"))
	default:
		ok := 0
		for _, d := range results {
			if d.Error == "" && d.Status >= 200 && d.Status < 400 {
				ok++
			}
		}
		switch {
		case ok == len(results):
			w.WriteHeader(http.StatusOK)
		case ok == 0:
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusMultiStatus)
		}
	}
}
