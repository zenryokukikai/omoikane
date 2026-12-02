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
	"encoding/json"
	"errors"
	"net/http"

	"github.com/zenryokukikai/omoikane/internal/auth"
	"github.com/zenryokukikai/omoikane/internal/connections"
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
	s, body, truncated, err := ws.GmailRead(r.Context(), req.ID, req.MaxBytes)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": "external", "message": s, "body": body, "truncated": truncated})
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
