package langfuse

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
)

// TraceSelector names the traces to erase: those whose Langfuse userId is
// one of UserIDs (a web user id, or "tenant:<id>" — the fallback label of
// work done without a user, see userIDFromCtx) or whose sessionId is one of
// SessionIDs (the chat session id GinMiddleware puts on chat requests).
type TraceSelector struct {
	UserIDs    []string
	SessionIDs []string
}

// EraseResult counts what EraseTraces did.
type EraseResult struct {
	// Found is the number of distinct trace ids listed.
	Found int
	// Deleted is the number of ids Langfuse accepted for deletion (it
	// removes them asynchronously: traces, observations, scores, media and
	// the logged ingestion files).
	Deleted int
	// Truncated is true when a filter had more traces than maxEraseTraces:
	// the rest is left for a later run.
	Truncated bool
	// Marker is the archive re-export request written for the found ids
	// ("" when there is no archive or nothing was found).
	Marker string
}

const (
	// erasePageLimit is the largest page GET /api/public/traces accepts.
	erasePageLimit = 100
	// eraseDeleteBatch is the most ids DELETE /api/public/traces accepts.
	eraseDeleteBatch = 1000
	// maxEraseTraces bounds one run (a runaway filter must not list the
	// whole project).
	maxEraseTraces = 100000
	// eraseFromTimestamp is sent on every list: a server configured with
	// LANGFUSE_API_TRACES_DEFAULT_DATE_RANGE_DAYS would otherwise only
	// list the last days.
	eraseFromTimestamp = "1970-01-01T00:00:00.000Z"
)

// EraseTraces deletes the traces the selector names through the public API
// (Langfuse v3: GET /api/public/traces?userId|sessionId, paged, then
// DELETE /api/public/traces {traceIds}). Every id is listed first and
// deleted afterwards: Langfuse deletes in the background, so a page read
// right after a delete would still hold the same traces. A disabled
// manager does nothing. On error the result counts what was done so far.
func (m *Manager) EraseTraces(ctx context.Context, sel TraceSelector) (EraseResult, error) {
	var res EraseResult
	if !m.Enabled() {
		return res, nil
	}
	seen := map[string]struct{}{}
	var ids []string
	list := func(param, value string) error {
		value = strings.TrimSpace(value)
		if value == "" {
			return nil
		}
		for page := 1; ; page++ {
			if len(ids) >= maxEraseTraces {
				res.Truncated = true
				return nil
			}
			got, err := m.listTraceIDs(ctx, param, value, page)
			if err != nil {
				return err
			}
			for _, id := range got {
				if _, ok := seen[id]; ok || id == "" {
					continue
				}
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
			// a short page is the last one (meta.totalPages is not trusted:
			// a count racing with ingestion could stop the walk early)
			if len(got) < erasePageLimit {
				return nil
			}
		}
	}
	for _, u := range sel.UserIDs {
		if err := list("userId", u); err != nil {
			res.Found = len(ids)
			return res, err
		}
	}
	for _, sid := range sel.SessionIDs {
		if err := list("sessionId", sid); err != nil {
			res.Found = len(ids)
			return res, err
		}
	}
	res.Found = len(ids)
	// the archive keeps day files forever: ask the archiver to rewrite the
	// days of these traces once Langfuse has deleted them. Written first,
	// so a failed marker leaves the traces (and the retry) in place.
	if len(ids) > 0 && m.archive != nil {
		key, body := reexportMarker(m.cfg.Archive.Prefix, ids, time.Now())
		if err := m.archive.put(ctx, key, body); err != nil {
			return res, fmt.Errorf("langfuse: archive re-export marker: %w", err)
		}
		res.Marker = key
		logger.Infof(ctx, "[Langfuse] archive re-export requested for %d traces (%s)", len(ids), key)
	}
	for start := 0; start < len(ids); start += eraseDeleteBatch {
		end := min(start+eraseDeleteBatch, len(ids))
		payload, err := json.Marshal(map[string]any{"traceIds": ids[start:end]})
		if err != nil {
			return res, err
		}
		if _, err := m.publicRequest(ctx, http.MethodDelete, "/api/public/traces", payload); err != nil {
			return res, err
		}
		res.Deleted += end - start
	}
	return res, nil
}

// listTraceIDs reads one page of trace ids (core fields only: no
// input/output is transferred).
func (m *Manager) listTraceIDs(ctx context.Context, param, value string, page int) ([]string, error) {
	q := url.Values{}
	q.Set(param, value)
	q.Set("page", strconv.Itoa(page))
	q.Set("limit", strconv.Itoa(erasePageLimit))
	q.Set("fields", "core")
	q.Set("fromTimestamp", eraseFromTimestamp)
	// only the organization labels repeat across deployments; user and
	// session ids are UUIDs and are listed unfiltered, so traces recorded
	// before LANGFUSE_ENVIRONMENT was set are erased too
	if m.cfg.Environment != "" && param == "userId" && strings.HasPrefix(value, "tenant:") {
		q.Set("environment", m.cfg.Environment)
	}
	body, err := m.publicRequest(ctx, http.MethodGet, "/api/public/traces?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("langfuse: decode trace list: %w", err)
	}
	ids := make([]string, 0, len(out.Data))
	for _, d := range out.Data {
		ids = append(ids, d.ID)
	}
	return ids, nil
}

// publicRequest calls the Langfuse public API with the project keys and
// returns the body of a 2xx answer. A 429 is retried a few times after the
// Retry-After the server asks for (bounded).
func (m *Manager) publicRequest(ctx context.Context, method, path string, payload []byte) ([]byte, error) {
	timeout := m.cfg.RequestTimeout
	if timeout <= 0 {
		timeout = scoreRequestTimeout
	}
	creds := base64.StdEncoding.EncodeToString([]byte(m.cfg.PublicKey + ":" + m.cfg.SecretKey))
	for attempt := 0; ; attempt++ {
		body, retryAfter, err := func() ([]byte, time.Duration, error) {
			rctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			var rb io.Reader
			if payload != nil {
				rb = bytes.NewReader(payload)
			}
			req, err := http.NewRequestWithContext(rctx, method, strings.TrimRight(m.cfg.Host, "/")+path, rb)
			if err != nil {
				return nil, 0, fmt.Errorf("langfuse: build request: %w", err)
			}
			req.Header.Set("Authorization", "Basic "+creds)
			if payload != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				// *url.Error quotes the whole URL, query (user and session
				// ids) included: keep only its cause
				var ue *url.Error
				if errors.As(err, &ue) {
					err = ue.Err
				}
				return nil, 0, fmt.Errorf("langfuse: %s %s: %w", method, pathOnly(path), err)
			}
			defer resp.Body.Close()
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			if resp.StatusCode == http.StatusTooManyRequests {
				wait := time.Second
				if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
					wait = time.Duration(min(s, 30)) * time.Second
				}
				return nil, wait, fmt.Errorf("langfuse: %s %s: %s", method, pathOnly(path), resp.Status)
			}
			if resp.StatusCode >= 300 {
				msg := strings.TrimSpace(string(data))
				if len(msg) > 512 {
					msg = msg[:512]
				}
				return nil, 0, fmt.Errorf("langfuse: %s %s: %s: %s", method, pathOnly(path), resp.Status, msg)
			}
			return data, 0, nil
		}()
		if err == nil || retryAfter == 0 || attempt >= 4 {
			return body, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(retryAfter):
		}
	}
}

// pathOnly drops the query (it carries user and session ids) from a path
// quoted in an error.
func pathOnly(path string) string {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		return path[:i]
	}
	return path
}

// EraseAccountTraces erases the traces of a deleted account (its user id
// labels and its chat sessions); the AccountDeletionService hook.
//
// "tenant:<id>" labels are erased only when LANGFUSE_ENVIRONMENT is set:
// organization ids are small integers that repeat across deployments, so
// when several backends (dev, prod) share one Langfuse project only the
// environment filter (sent on those listings only) keeps a sweep to this
// deployment's own traces. User and session ids are UUIDs and are listed
// unfiltered. labels is the number of user-id labels actually swept.
func (m *Manager) EraseAccountTraces(ctx context.Context, userIDs, sessionIDs []string) (found, deleted, labels int, err error) {
	if m.Enabled() && m.cfg.Environment == "" {
		kept := userIDs[:0:0]
		for _, u := range userIDs {
			if !strings.HasPrefix(u, "tenant:") {
				kept = append(kept, u)
			}
		}
		userIDs = kept
	}
	res, err := m.EraseTraces(ctx, TraceSelector{UserIDs: userIDs, SessionIDs: sessionIDs})
	if res.Truncated && err == nil {
		err = fmt.Errorf("langfuse: more than %d traces, the rest is left", maxEraseTraces)
	}
	return res.Found, res.Deleted, len(userIDs), err
}
