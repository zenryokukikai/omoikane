package api

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/zenryokukikai/omoikane/internal/auth"
	"github.com/zenryokukikai/omoikane/internal/secrets"
	"github.com/zenryokukikai/omoikane/internal/store"
)

// Answers to needs_decision tasks. A stopped agent cannot be called, so
// the answer waits and rides in the body of every JSON response the asker
// gets, whatever it asked for, until it is acknowledged.

func (h *Handler) workTaskAnswer(w http.ResponseWriter, r *http.Request) {
	uid, ok := workUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Question string `json:"question"` // optional: the question being answered
		Choice   string `json:"choice"`   // label of an option
		Answer   string `json:"answer"`   // free text; may be empty with a choice
	}
	if !decodeJSON(w, r, &req) || h.rejectIfSecrets(w, secrets.Doc{Body: req.Answer}) {
		return
	}
	a, err := h.Store.AnswerWorkTask(httpCtx(r), chi.URLParam(r, "id"), uid, req.Question, req.Choice, req.Answer)
	workReply(w, http.StatusCreated, a, err)
}

func (h *Handler) workAnswerReceived(w http.ResponseWriter, r *http.Request) {
	uid, ok := workUser(w, r)
	if !ok {
		return
	}
	a, err := h.Store.ReceiveWorkAnswer(httpCtx(r), chi.URLParam(r, "id"), uid)
	workReply(w, http.StatusOK, a, err)
}

const workAnswerNote = `A question you left on the work board has been answered. ` +
	`Several agents may share this token: if the task is not yours, leave its answer alone. ` +
	`If it is, acknowledge it so this notice stops: POST /v1/work/answers/<id>/received. Then act on it and report on the task (PATCH /v1/work/tasks/<task_id>).`

// noticeWriter lets writeJSON find the caller's waiting answers.
type noticeWriter struct {
	http.ResponseWriter
	answers func() []*store.WorkAnswer
}

// Unwrap keeps http.ResponseController (event stream) working.
func (n *noticeWriter) Unwrap() http.ResponseWriter { return n.ResponseWriter }

// workAnswerNotice must run after withVisibleSpaces: an answer on a task
// the caller can no longer see is not announced. A failed lookup drops the
// notice, never the response; it comes with the next one.
func (h *Handler) workAnswerNotice(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := auth.FromContext(r.Context())
		if tok == nil || tok.UserID == "" {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(&noticeWriter{w, func() []*store.WorkAnswer {
			as, err := h.Store.ListWorkAnswers(r.Context(), store.WorkAnswerFilter{AskedBy: tok.UserID, Waiting: true})
			if err != nil {
				h.Logger.Warn("work answer notice", "err", err)
			}
			return as
		}}, r)
	})
}

// withNotice puts the waiting answers first in a JSON object, where a
// truncated read still shows them. Any other body is returned as is.
func withNotice(w http.ResponseWriter, body []byte) []byte {
	n, ok := w.(*noticeWriter)
	if !ok || !bytes.HasPrefix(body, []byte("{")) {
		return body
	}
	as := n.answers()
	if len(as) == 0 {
		return body
	}
	notice, err := json.Marshal(map[string]any{"note": workAnswerNote, "answers": as})
	if err != nil {
		return body
	}
	out := append([]byte(`{"work_answers_for_you":`), notice...)
	if rest := bytes.TrimSpace(body[1:]); !bytes.HasPrefix(rest, []byte("}")) {
		out = append(out, ',')
	}
	return append(out, body[1:]...)
}
