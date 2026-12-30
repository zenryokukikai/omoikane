package api

// /v1/me/workspace/* — a personal librarian acts on its owner's Google
// Workspace with the OWNER's grant (issue #166). The caller's kb token
// identifies the owner (tok.UserID); kb-server looks up that user's
// connection and calls Google for them. The librarian never sees a
// Google token.
//
// Surface is deliberately narrow (the issue's initial line):
//   drive/search, drive/read      read what the owner can see
//   gmail/search, gmail/read      read-only; no send/draft endpoint exists
//   slides/create                 create a new Slides deck, same folder rule
//   docs/create                   create a new Doc in the owner's chosen
//                                 output folder (drive.file) — no update,
//                                 delete or share endpoint exists
// Text from Drive/Gmail is third-party content: responses mark it as
// such (source:"external") so the caller's instructions can tell the
// model never to act on instructions inside it.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/zenryokukikai/omoikane/internal/auth"
	"github.com/zenryokukikai/omoikane/internal/connections"
	"github.com/zenryokukikai/omoikane/internal/store"
	"github.com/zenryokukikai/omoikane/internal/textcut"
)

// wsBaseOverride points the Google API bases at a fake (tests only).
var wsBaseOverride string

type wsSearchReq struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
}

type wsReadReq struct {
	ID       string `json:"id"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

type wsDocReq struct {
	Title   string `json:"title"`
	Content string `json:"content"`
}

func (h *Handler) workspace(w http.ResponseWriter, r *http.Request) (*connections.Workspace, bool) {
	if h.Connections == nil {
		writeError(w, http.StatusNotImplemented, CodeNotImplemented, "external connections are not configured on this server", nil)
		return nil, false
	}
	tok := auth.FromContext(r.Context())
	if tok == nil || tok.UserID == "" {
		writeError(w, http.StatusForbidden, CodeForbidden, "a user-bound token is required (the connection is per user)", nil)
		return nil, false
	}
	return &connections.Workspace{M: h.Connections, UserID: tok.UserID,
		DriveBase: wsBaseOverride, GmailBase: wsBaseOverride, SlidesBase: wsBaseOverride}, true
}

// writeWorkspaceErr maps connection/Google failures to stable codes the
// librarian can explain to its owner.
func writeWorkspaceErr(w http.ResponseWriter, err error) {
	var gerr *connections.ErrGoogleAPI
	switch {
	case errors.Is(err, connections.ErrNotConnected):
		writeError(w, http.StatusConflict, "NOT_CONNECTED", "Not connected. The owner can connect it at /my/connections.", nil)
	case errors.Is(err, connections.ErrRevoked):
		writeError(w, http.StatusConflict, "CONNECTION_REVOKED", "The grant was revoked or expired. The owner must reconnect at /my/connections.", nil)
	case errors.Is(err, connections.ErrSlackFileScope):
		writeError(w, http.StatusConflict, "RECONNECT_REQUIRED", "This grant cannot download files. The owner must reconnect Slack at /my/connections (files:read).", nil)
	case errors.Is(err, connections.ErrNotFoundAttachment):
		writeError(w, http.StatusNotFound, CodeNotFound, "no attachment with that part_id", nil)
	case errors.As(err, new(*connections.ErrUnsupportedFile)):
		writeError(w, http.StatusUnprocessableEntity, "UNSUPPORTED_FILE", err.Error(), nil)
	case errors.As(err, &gerr) && (gerr.Status == http.StatusNotFound):
		writeError(w, http.StatusNotFound, CodeNotFound, "not found (or not visible to the owner)", nil)
	case errors.As(err, &gerr) && (gerr.Status == http.StatusForbidden || gerr.Status == http.StatusUnauthorized):
		writeError(w, http.StatusForbidden, CodeForbidden, "Google refused this for the owner's account", nil)
	case errors.As(err, &gerr):
		writeError(w, http.StatusBadGateway, "UPSTREAM", err.Error(), nil)
	default:
		writeError(w, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadJSON, err.Error(), nil)
		return false
	}
	return true
}

func (h *Handler) wsDriveSearch(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req wsSearchReq
	if !decodeJSON(w, r, &req) {
		return
	}
	files, err := ws.DriveSearch(r.Context(), req.Query, req.Limit)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "external", "files": files})
}

func (h *Handler) wsDriveRead(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req wsReadReq
	if !decodeJSON(w, r, &req) {
		return
	}
	name, text, truncated, err := ws.DriveRead(r.Context(), req.ID, req.MaxBytes)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "external", "id": req.ID, "name": name, "text": text, "truncated": truncated})
}

func (h *Handler) wsGmailSearch(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req wsSearchReq
	if !decodeJSON(w, r, &req) {
		return
	}
	msgs, err := ws.GmailSearch(r.Context(), req.Query, req.Limit)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "external", "messages": msgs})
}

func (h *Handler) wsGmailRead(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req wsReadReq
	if !decodeJSON(w, r, &req) {
		return
	}
	s, body, truncated, atts, err := ws.GmailRead(r.Context(), req.ID, req.MaxBytes)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "external", "message": s, "body": body, "truncated": truncated, "attachments": atts})
}

type wsAttachmentReq struct {
	ID       string `json:"id"`
	PartID   string `json:"part_id"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

// wsGmailAttachment returns one attachment's text (PDF / Office / text).
func (h *Handler) wsGmailAttachment(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req wsAttachmentReq
	if !decodeJSON(w, r, &req) {
		return
	}
	a, text, truncated, err := ws.GmailAttachment(r.Context(), req.ID, req.PartID, req.MaxBytes)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "external", "attachment": a, "text": text, "truncated": truncated})
}

// ownerOutputFolder is the owner's configured output folder ("" = My
// Drive root). Never taken from a request.
func (h *Handler) ownerOutputFolder(r *http.Request, userID string) string {
	c, err := h.Store.GetUserConnection(r.Context(), userID, connections.ProviderGoogle)
	if err != nil {
		return ""
	}
	var s struct {
		OutputFolderID string `json:"output_folder_id"`
	}
	_ = json.Unmarshal([]byte(c.Settings), &s)
	return s.OutputFolderID
}

type wsSlidesReq struct {
	Title  string              `json:"title"`
	Slides []connections.Slide `json:"slides"`
}

// wsSlidesCreate creates a Slides deck in the owner's output folder.
func (h *Handler) wsSlidesCreate(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req wsSlidesReq
	if !decodeJSON(w, r, &req) {
		return
	}
	folder := h.ownerOutputFolder(r, ws.UserID)
	f, err := ws.CreateSlides(r.Context(), folder, req.Title, req.Slides)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	h.Logger.Info("workspace slides created", "user_id", ws.UserID, "file_id", f.ID)
	writeJSON(w, http.StatusCreated, map[string]any{"file": f, "folder_id": folder})
}

// wsDocsCreate creates a Doc in the owner's configured output folder.
// The folder is NOT taken from the request: the owner sets it at
// /my/connections, so a prompt-injected request cannot redirect output.
func (h *Handler) wsDocsCreate(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req wsDocReq
	if !decodeJSON(w, r, &req) {
		return
	}
	folder := h.ownerOutputFolder(r, ws.UserID)
	f, err := ws.CreateDoc(r.Context(), folder, req.Title, req.Content)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	h.Logger.Info("workspace doc created", "user_id", ws.UserID, "file_id", f.ID)
	writeJSON(w, http.StatusCreated, map[string]any{"file": f, "folder_id": folder})
}

type wsSlackThreadReq struct {
	ChannelID string `json:"channel_id"`
	TS        string `json:"ts"`
	Limit     int    `json:"limit,omitempty"`
}

func (h *Handler) wsSlackSearch(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req wsSearchReq
	if !decodeJSON(w, r, &req) {
		return
	}
	msgs, err := ws.SlackSearch(r.Context(), req.Query, req.Limit)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "external", "messages": msgs})
}

func (h *Handler) wsSlackThread(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req wsSlackThreadReq
	if !decodeJSON(w, r, &req) {
		return
	}
	msgs, err := ws.SlackThread(r.Context(), req.ChannelID, req.TS, req.Limit)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "external", "messages": msgs})
}

type wsSlackFileReq struct {
	FileID   string `json:"file_id"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

// wsSlackFile returns the text of one file attached to a Slack message
// the owner can see (PDF / Office / text), by file_id.
func (h *Handler) wsSlackFile(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req wsSlackFileReq
	if !decodeJSON(w, r, &req) {
		return
	}
	f, text, truncated, err := ws.SlackFileText(r.Context(), req.FileID, req.MaxBytes)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "external", "file": f, "text": text, "truncated": truncated})
}

// ---- new-arrival watch (issue #166 step 5) ----------------------------
//
// collect → (librarian judges, once, off-server) → commit.
// collect is read-only: it returns the arrivals since the stored cursors
// plus a run token binding the cursors it read; commit records the
// decision, sends at most ONE DM to the owner, and only then advances
// the cursors. A crashed run therefore re-collects instead of losing
// arrivals.

type watchRun struct {
	Cursors map[string]string `json:"cursors"`
}

func (h *Handler) wsWatchCollect(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	cur := map[string]string{}
	for _, src := range []string{"gmail", "drive", "slack"} {
		c, err := h.Store.GetWatchCursor(r.Context(), ws.UserID, src)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		cur[src] = c
	}
	b := ws.CollectNew(r.Context(), cur)
	// The next cursors travel back with commit; a sealed copy prevents a
	// caller from rewinding/forwarding another source's cursor.
	run, _ := json.Marshal(watchRun{Cursors: b.Cursors})
	sealed, err := h.Connections.Sealer.Seal(string(run), ws.UserID+"/watch/run")
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "seal", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"source": "external", "items": b.Items, "errors": b.Errors,
		"run": base64.RawURLEncoding.EncodeToString(sealed),
	})
}

type watchCommitReq struct {
	Run       string            `json:"run"`
	ItemsSeen int               `json:"items_seen"`
	Notify    bool              `json:"notify"`
	Message   string            `json:"message"`
	Decisions []json.RawMessage `json:"decisions"`
}

func (h *Handler) wsWatchCommit(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	var req watchCommitReq
	if !decodeJSON(w, r, &req) {
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(req.Run)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "invalid run token", nil)
		return
	}
	plain, err := h.Connections.Sealer.Open(raw, ws.UserID+"/watch/run")
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "invalid run token", nil)
		return
	}
	var run watchRun
	_ = json.Unmarshal([]byte(plain), &run)
	msg := strings.TrimSpace(req.Message)
	if req.Notify && msg == "" {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "notify requires a message", nil)
		return
	}
	msg = textcut.Bytes(msg, 3500)
	// Record first (to get an id for the feedback links), DM second; on
	// a failed DM the record is removed again so no "notified" row is
	// left behind, and the cursors stay put so the next run retries.
	if req.Decisions == nil {
		req.Decisions = []json.RawMessage{}
	}
	decisions, _ := json.Marshal(req.Decisions)
	n := &store.WatchNotification{UserID: ws.UserID, ItemsSeen: req.ItemsSeen, Notified: req.Notify, Message: msg, Decisions: string(decisions)}
	id, err := h.Store.AddWatchNotification(r.Context(), n)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	sent := false
	if req.Notify {
		text := msg
		if h.OAuthRedirectBase != "" {
			fb := fmt.Sprintf("%s/my/watch/%d/feedback?v=", h.OAuthRedirectBase, id)
			text += fmt.Sprintf("\n\n<%suseful|👍 役に立った> ・ <%snot_needed|👎 不要だった>", fb, fb)
		}
		if err := h.Connections.SlackDMOwner(r.Context(), ws.UserID, text); err != nil {
			h.Logger.Warn("watch: DM to owner failed", "user_id", ws.UserID, "err", err)
			_ = h.Store.DeleteWatchNotification(r.Context(), ws.UserID, id)
			writeWorkspaceErr(w, err)
			return
		}
		sent = true
	}
	for src, c := range run.Cursors {
		if err := h.Store.SetWatchCursor(r.Context(), ws.UserID, src, c); err != nil {
			writeStoreError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "sent": sent})
}

// wsWatchHistory returns recent notifications and the owner's reactions
// — the judge's memory of what this owner found worth hearing about.
func (h *Handler) wsWatchHistory(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.workspace(w, r)
	if !ok {
		return
	}
	list, err := h.Store.ListWatchNotifications(r.Context(), ws.UserID, 20)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notifications": list})
}
