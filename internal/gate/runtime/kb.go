package runtime

// The omoikane HTTP surface the gate binary talks to, behind the KB
// interface so the whole runtime is testable against httptest and
// swappable once real endpoints can be verified end to end.
//
// Endpoint map (all with the gateway-scoped bearer token):
//
//	ListLibrarians      GET  /v1/gateway/librarians
//	PostAssistantReply  POST /v1/librarian/chat                 (author stamped)
//	BroadcastStatus     POST /v1/events/broadcast               (author stamped)
//	ListMessagesSince   GET  /v1/librarian/threads/{id}/messages (author stamped)
//	ListGatewayThreads  GET  /v1/gateway/instances/{id}/threads
//	Advance             PUT  /v1/gateway/threads/{id}/cursor
//	StreamEvents        GET  /v1/events                         (SSE)
//
// TOKEN CONTRACT (G3a adversarial review, MEDIUM): the gateway token is
// issued USER-LESS — user_id empty, scope "gateway". The server's stamp
// path is fail-closed regardless (issue #104 G3c hardened mayUseThread
// so a gateway stamp confers exactly the stamped user's ownership, never
// the token's own role), but a user-less token remains the correct issue
// form: nothing in this binary depends on the token carrying a user.
// Issue it with the admin CLI leaving user_id blank.
//
// The replay read stamps ?author_user_id=<thread owner> so the
// ownership check on the server runs as the owner — the user-less
// gateway token otherwise 404s on a talk thread it does not own.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zenryokukikai/omoikane/internal/textcut"
)

// Librarian is one row of GET /v1/gateway/librarians: an ACTIVE
// personal librarian, its owner, and its registered gate instance
// ("" = not yet provisioned on the admin plane — not connectable).
type Librarian struct {
	UserID         string `json:"user_id"`
	AgentID        string `json:"agent_id"`
	Name           string `json:"name"`
	GateInstanceID string `json:"gate_instance_id"`
}

// GatewayThread is one row of GET /v1/gateway/instances/{id}/threads:
// a /talk thread routed through the gateway, with its replay cursor
// (the newest message id confirmed sent; "" = replay from the start).
type GatewayThread struct {
	ThreadID          string `json:"thread_id"`
	LastSentMessageID string `json:"last_sent_message_id"`
}

// ChatMessage is the slice of a stored librarian_chat message the
// replay path needs. Extra members in the server response are ignored.
type ChatMessage struct {
	ID           string `json:"id"`
	AuthorRole   string `json:"author_role"`
	AuthorUserID string `json:"author_user_id"`
	Content      string `json:"content"`
}

// StreamEvent is one SSE frame: the event name and its data payload.
type StreamEvent struct {
	Type string
	Data json.RawMessage
}

// RejectedError marks an HTTP outcome where the server DEFINITELY did
// not store the request (4xx). Everything else — 5xx, timeout,
// transport failure — is indeterminate and must be treated as the
// unknown outcome (no fabrication, spec §7).
type RejectedError struct {
	Status int
	Body   string
}

func (e *RejectedError) Error() string {
	return fmt.Sprintf("kb rejected request: HTTP %d: %s", e.Status, e.Body)
}

// KB is the omoikane API from the gate's seat.
type KB interface {
	// ListLibrarians returns the connection roster.
	ListLibrarians(ctx context.Context) ([]Librarian, error)
	// ListGatewayThreads returns the gateway-routed /talk threads of
	// one gate instance with their replay cursors.
	ListGatewayThreads(ctx context.Context, instanceID string) ([]GatewayThread, error)
	// PostAssistantReply stores one librarian reply into threadID,
	// attributed to authorUserID (the instance's owner), and returns
	// the stored message id. A *RejectedError means definitively not
	// stored; any other error means unknown.
	PostAssistantReply(ctx context.Context, threadID, authorUserID, text string) (messageID string, err error)
	// BroadcastStatus publishes an ephemeral chat.status event for
	// threadID as authorUserID. done=true is the terminal "reply
	// finished" marker; otherwise text is the progress label.
	BroadcastStatus(ctx context.Context, threadID, authorUserID, text string, done bool) error
	// ListMessagesSince returns up to limit messages of threadID newer
	// than sinceID (all from the beginning when sinceID is ""), oldest
	// first. authorUserID is the thread owner the read is stamped as
	// (?author_user_id=): the user-less gateway token cannot otherwise
	// read a talk thread it does not own. "" omits the stamp.
	ListMessagesSince(ctx context.Context, threadID, sinceID, authorUserID string, limit int) ([]ChatMessage, error)
	// StreamEvents opens the SSE stream and emits events until the
	// stream breaks, then closes the channel. The caller reconnects.
	StreamEvents(ctx context.Context) (<-chan StreamEvent, error)
}

// CursorStore advances the per-thread replay cursor
// (talk_gate_bindings.last_sent_message_id). The cursor is READ from
// the thread list (GatewayThread.LastSentMessageID).
type CursorStore interface {
	// Advance records messageID as sent for threadID.
	Advance(ctx context.Context, threadID, messageID string) error
}

// noCursorStore degrades cursor tracking to a no-op: Advance drops the
// write, so every connect replays from the thread start. It is the
// fallback for a Config whose injected KB does not implement
// CursorStore (the real httpKB does — see New()). Correctness holds
// without a cursor: event origin (= message id) is the idempotency key,
// so re-sent history dedupes core-side; the cursor is purely a
// replay-cost optimization.
type noCursorStore struct{}

func (noCursorStore) Advance(context.Context, string, string) error {
	return nil
}

// httpKB is the real client.
type httpKB struct {
	base  string
	token string
	hc    *http.Client
	// sseClient has no global timeout (a stream lives arbitrarily
	// long); request cancellation comes from the context.
	sseClient *http.Client
}

func newHTTPKB(baseURL, token string) *httpKB {
	return &httpKB{
		base:      strings.TrimRight(baseURL, "/"),
		token:     token,
		hc:        &http.Client{Timeout: 30 * time.Second},
		sseClient: &http.Client{},
	}
}

func (k *httpKB) newRequest(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, k.base+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	req.Header.Set("Authorization", "Bearer "+k.token)
	return req, nil
}

// doJSON runs one request and decodes a 2xx body into out (out nil =
// body discarded). Non-2xx: 4xx becomes *RejectedError (definitely not
// stored), 5xx a plain error (indeterminate).
func (k *httpKB) doJSON(ctx context.Context, method, path string, body, out any) error {
	req, err := k.newRequest(ctx, method, path, body)
	if err != nil {
		return err
	}
	resp, err := k.hc.Do(req)
	if err != nil {
		return fmt.Errorf("kb: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("kb: %s %s: read response: %w", method, path, err)
	}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				return fmt.Errorf("kb: %s %s: bad success body: %w", method, path, err)
			}
		}
		return nil
	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		return &RejectedError{Status: resp.StatusCode, Body: truncateBody(raw, 200)}
	default:
		return fmt.Errorf("kb: %s %s: HTTP %d: %s", method, path, resp.StatusCode, truncateBody(raw, 200))
	}
}

func truncateBody(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return textcut.Bytes(string(b), n) + "…"
}

func (k *httpKB) ListLibrarians(ctx context.Context) ([]Librarian, error) {
	var out struct {
		Librarians []Librarian `json:"librarians"`
	}
	if err := k.doJSON(ctx, http.MethodGet, "/v1/gateway/librarians", nil, &out); err != nil {
		return nil, err
	}
	return out.Librarians, nil
}

func (k *httpKB) PostAssistantReply(ctx context.Context, threadID, authorUserID, text string) (string, error) {
	body := map[string]any{
		"thread_id":      threadID,
		"author_role":    "assistant",
		"author_user_id": authorUserID,
		"intent":         "observation",
		"content":        text,
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := k.doJSON(ctx, http.MethodPost, "/v1/librarian/chat", body, &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		// Stored-but-unidentifiable: without the id there is no origin
		// to answer, and delivered-with-empty-origin is a wire error.
		// Treat as indeterminate (plain error → unknown outcome).
		return "", errors.New("kb: chat post succeeded without a message id")
	}
	return out.ID, nil
}

func (k *httpKB) BroadcastStatus(ctx context.Context, threadID, authorUserID, text string, done bool) error {
	data := map[string]any{"thread_id": threadID}
	if done {
		data["done"] = true
	} else {
		data["text"] = text
	}
	body := map[string]any{
		"type":           "chat.status",
		"data":           data,
		"author_user_id": authorUserID,
	}
	return k.doJSON(ctx, http.MethodPost, "/v1/events/broadcast", body, nil)
}

func (k *httpKB) ListMessagesSince(ctx context.Context, threadID, sinceID, authorUserID string, limit int) ([]ChatMessage, error) {
	q := url.Values{}
	if sinceID != "" {
		q.Set("since", sinceID)
	}
	if authorUserID != "" {
		// Gateway stamp: the read runs as the thread owner so the
		// user-less gateway token clears the ownership check (#104 G3c).
		q.Set("author_user_id", authorUserID)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/librarian/threads/" + url.PathEscape(threadID) + "/messages"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out struct {
		Messages []ChatMessage `json:"messages"`
	}
	if err := k.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Messages, nil
}

// ListGatewayThreads reads GET /v1/gateway/instances/{id}/threads.
func (k *httpKB) ListGatewayThreads(ctx context.Context, instanceID string) ([]GatewayThread, error) {
	var out struct {
		Threads []GatewayThread `json:"threads"`
	}
	path := "/v1/gateway/instances/" + url.PathEscape(instanceID) + "/threads"
	if err := k.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Threads, nil
}

// Advance records messageID as the newest dispatched id for threadID via
// PUT /v1/gateway/threads/{id}/cursor.
func (k *httpKB) Advance(ctx context.Context, threadID, messageID string) error {
	path := "/v1/gateway/threads/" + url.PathEscape(threadID) + "/cursor"
	return k.doJSON(ctx, http.MethodPut, path, map[string]string{"message_id": messageID}, nil)
}

// StreamEvents opens GET /v1/events and parses the SSE wire minimally:
// "event:" names the type, "data:" lines accumulate the payload, a
// blank line dispatches. Comment lines (": ping") are keep-alives.
func (k *httpKB) StreamEvents(ctx context.Context) (<-chan StreamEvent, error) {
	req, err := k.newRequest(ctx, http.MethodGet, "/v1/events", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := k.sseClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("kb: open event stream: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		resp.Body.Close()
		return nil, fmt.Errorf("kb: event stream HTTP %d: %s", resp.StatusCode, string(body))
	}
	ch := make(chan StreamEvent, 16)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		scanSSE(ctx, resp.Body, ch)
	}()
	return ch, nil
}

// scanSSE reads one SSE stream until EOF/error, emitting completed
// events. Split out for direct testing.
func scanSSE(ctx context.Context, r io.Reader, ch chan<- StreamEvent) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var evType string
	var data []byte
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if evType != "" && len(data) > 0 {
				select {
				case ch <- StreamEvent{Type: evType, Data: json.RawMessage(data)}:
				case <-ctx.Done():
					return
				}
			}
			evType, data = "", nil
		case strings.HasPrefix(line, ":"):
			// comment / heartbeat
		case strings.HasPrefix(line, "event:"):
			evType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:"))...)
		}
	}
}
