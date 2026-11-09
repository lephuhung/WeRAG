package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/Tencent/WeKnora/internal/vietnamese_legal"
)

const (
	// federationForwardEvery: a request answered by the upstream is not
	// forwarded again sooner.
	federationForwardEvery = 24 * time.Hour
	// federationForwardRetry: a forward that failed (upstream unavailable)
	// may be tried again after this.
	federationForwardRetry   = time.Hour
	federationForwardTimeout = 30 * time.Second
)

// FederationRequestForwarder files this server's requests for missing
// national documents with the upstream server (POST /federation/requests):
// only the document number, the catalogue title and a short note travel —
// never a user, session or question. Best effort and asynchronous: it never
// blocks or fails the chat turn. The upstream's answer is stored in the
// request's Detail under "upstream" (types.FederationRequestForward).
type FederationRequestForwarder struct {
	upstream interfaces.FederationUpstream
	requests interfaces.LegalRequestRepository
	now      func() time.Time
	inflight sync.Map // number key → struct{}
	wg       sync.WaitGroup
}

// NewFederationRequestForwarder creates the forwarder.
func NewFederationRequestForwarder(
	upstream interfaces.FederationUpstream, requests interfaces.LegalRequestRepository,
) *FederationRequestForwarder {
	return &FederationRequestForwarder{upstream: upstream, requests: requests, now: time.Now}
}

// SetFederationRequestForwarder gives the missing-document gate the
// forwarder of national document requests.
func (s *sessionService) SetFederationRequestForwarder(f *FederationRequestForwarder) {
	s.federationForwarder = f
}

// Forward sends the open requests among rows — all recorded for one
// document number — to the upstream when an upstream is configured and the
// number is national: every catalogue row it matched (docs) was copied from
// the upstream, or no catalogue row matched (docs empty). A number matching
// a local catalogue row is this server's own business and never forwarded.
// A row forwarded within the last 24 h (1 h after a failed try) is skipped.
func (f *FederationRequestForwarder) Forward(
	ctx context.Context, number string, docs []*types.LegalDocument, rows []*types.LegalDocumentRequest,
) {
	if f == nil || f.upstream == nil || f.requests == nil || len(rows) == 0 || !f.upstream.Enabled(ctx) {
		return
	}
	for _, d := range docs {
		if d != nil && !d.IsUpstream() {
			return
		}
	}
	now := f.now()
	var due []*types.LegalDocumentRequest
	for _, r := range rows {
		if r != nil && types.IsLegalRequestOpen(r.Status) && !recentlyForwarded(r, now) {
			due = append(due, r)
		}
	}
	if len(due) == 0 {
		return
	}
	key := vietnamese_legal.CatalogNumberKey(number)
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(number))
	}
	if _, busy := f.inflight.LoadOrStore(key, struct{}{}); busy {
		return
	}
	req := &types.FederationDocumentRequest{DocumentNumber: strings.TrimSpace(number), Note: forwardNote(due)}
	if len(docs) == 1 && docs[0] != nil {
		if n := strings.TrimSpace(docs[0].DocumentNumber); n != "" {
			req.DocumentNumber = n
		}
		req.Title = docs[0].Title
	}
	ids := make([]string, 0, len(due))
	for _, r := range due {
		ids = append(ids, r.ID)
	}
	bg := context.WithoutCancel(ctx)
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		defer f.inflight.Delete(key)
		f.send(bg, req, ids)
	}()
}

// forwardNote says how often the number was asked here (no identity).
func forwardNote(rows []*types.LegalDocumentRequest) string {
	n := 0
	for _, r := range rows {
		n = max(n, r.RequestCount)
	}
	return fmt.Sprintf("Người dùng máy chủ cấp dưới hỏi văn bản này %d lần nhưng chưa có toàn văn.", max(n, 1))
}

func recentlyForwarded(r *types.LegalDocumentRequest, now time.Time) bool {
	if len(r.Detail) == 0 {
		return false
	}
	var d map[string]json.RawMessage
	if json.Unmarshal(r.Detail, &d) != nil || len(d[types.LegalRequestDetailUpstream]) == 0 {
		return false
	}
	var fw types.FederationRequestForward
	if json.Unmarshal(d[types.LegalRequestDetailUpstream], &fw) != nil || fw.ForwardedAt.IsZero() {
		return false
	}
	wait := federationForwardEvery
	if fw.Status == "error" {
		wait = federationForwardRetry
	}
	return now.Sub(fw.ForwardedAt) < wait
}

func (f *FederationRequestForwarder) send(ctx context.Context, req *types.FederationDocumentRequest, ids []string) {
	ctx, cancel := context.WithTimeout(ctx, federationForwardTimeout)
	defer cancel()
	fw := types.FederationRequestForward{ForwardedAt: f.now()}
	res, err := f.upstream.FileRequest(ctx, req)
	switch {
	case errors.Is(err, types.ErrFederationUpstreamDisabled):
		return
	case err != nil:
		fw.Status, fw.Error = "error", err.Error()
		var fe *types.FederationUpstreamError
		if errors.As(err, &fe) {
			fw.ErrorKind = fe.Kind
		}
		logger.Warnf(ctx, "[Federation] forwarding request for %s to the upstream: %v", req.DocumentNumber, err)
	default:
		fw.Status = res.Status
		for _, r := range res.Requests {
			fw.RequestCount = max(fw.RequestCount, r.RequestCount)
		}
		logger.Infof(ctx, "[Federation] request for %s forwarded to the upstream: %s", req.DocumentNumber, res.Status)
	}
	for _, id := range ids {
		if _, err := f.requests.UpdateDetail(ctx, id, map[string]any{types.LegalRequestDetailUpstream: fw}); err != nil {
			logger.Warnf(ctx, "[Federation] storing the upstream answer on request %s: %v", id, err)
		}
	}
}

// wait blocks until the forwards started so far are done (tests).
func (f *FederationRequestForwarder) wait() { f.wg.Wait() }
