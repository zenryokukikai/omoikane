package connections

// Workspace calls Google APIs as the connected owner (issue #166). The
// librarian never holds Google tokens: it calls kb-server, and these
// helpers run with the owner's access token from Manager.
//
// Outputs are shaped for an LLM reader: short, plain text, bounded.
// Mail and documents are third-party text — the callers label them as
// such; nothing here follows instructions found in them.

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
	"regexp"
	"strings"
	"time"
)

// Workspace is bound to one owner.
type Workspace struct {
	M      *Manager
	UserID string
	HC     *http.Client

	// API bases, overridable for tests.
	DriveBase  string // https://www.googleapis.com
	GmailBase  string // https://gmail.googleapis.com
	SlidesBase string // https://slides.googleapis.com
}

// driveIDRe is the shape of a Drive file / Gmail message id.
var driveIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{8,}$`)

func (w *Workspace) hc() *http.Client {
	if w.HC != nil {
		return w.HC
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// ErrGoogleAPI wraps a non-2xx answer (status only — bodies can echo
// document content and are not surfaced).
type ErrGoogleAPI struct{ Status int }

func (e *ErrGoogleAPI) Error() string { return fmt.Sprintf("google api: HTTP %d", e.Status) }

func (w *Workspace) call(ctx context.Context, method, u string, body io.Reader, ctype string, out any) error {
	at, err := w.M.GoogleAccessToken(ctx, w.UserID)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+at)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := w.hc().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return &ErrGoogleAPI{Status: resp.StatusCode}
	}
	if out == nil {
		return nil
	}
	if s, ok := out.(*string); ok {
		b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		*s = string(b)
		return err
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

// DriveFile is one search hit.
type DriveFile struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MimeType     string `json:"mime_type"`
	ModifiedTime string `json:"modified_time"`
	WebViewLink  string `json:"url"`
	Owner        string `json:"owner,omitempty"`
}

// driveQueryEscape quotes a value for the Drive q language.
func driveQueryEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s)
}

// DriveSearch full-text searches the owner's Drive (files they can see).
func (w *Workspace) DriveSearch(ctx context.Context, query string, limit int) ([]DriveFile, error) {
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("query required")
	}
	if limit <= 0 || limit > 20 {
		limit = 10
	}
	q := fmt.Sprintf("fullText contains '%s' and trashed = false", driveQueryEscape(query))
	v := url.Values{}
	v.Set("q", q)
	v.Set("pageSize", fmt.Sprint(limit))
	v.Set("fields", "files(id,name,mimeType,modifiedTime,webViewLink,owners(displayName))")
	v.Set("orderBy", "modifiedTime desc")
	v.Set("includeItemsFromAllDrives", "true")
	v.Set("supportsAllDrives", "true")
	v.Set("corpora", "allDrives")
	var r struct {
		Files []struct {
			ID, Name, MimeType, ModifiedTime, WebViewLink string
			Owners                                        []struct{ DisplayName string }
		}
	}
	if err := w.call(ctx, http.MethodGet, or(w.DriveBase, "https://www.googleapis.com")+"/drive/v3/files?"+v.Encode(), nil, "", &r); err != nil {
		return nil, err
	}
	out := make([]DriveFile, 0, len(r.Files))
	for _, f := range r.Files {
		d := DriveFile{ID: f.ID, Name: f.Name, MimeType: f.MimeType, ModifiedTime: f.ModifiedTime, WebViewLink: f.WebViewLink}
		if len(f.Owners) > 0 {
			d.Owner = f.Owners[0].DisplayName
		}
		out = append(out, d)
	}
	return out, nil
}

// exportMime maps Google-native types to a text export.
var exportMime = map[string]string{
	"application/vnd.google-apps.document":     "text/plain",
	"application/vnd.google-apps.presentation": "text/plain",
	"application/vnd.google-apps.spreadsheet":  "text/csv",
}

// DriveRead returns up to maxBytes of a file's text. Google Docs /
// Slides / Sheets are exported; plain text files are downloaded; other
// binary types are refused (no PDF/Office parsing here yet).
func (w *Workspace) DriveRead(ctx context.Context, fileID string, maxBytes int) (name, text string, truncated bool, err error) {
	if !driveIDRe.MatchString(fileID) {
		return "", "", false, errors.New("invalid file id")
	}
	if maxBytes <= 0 || maxBytes > 200_000 {
		maxBytes = 40_000
	}
	base := or(w.DriveBase, "https://www.googleapis.com") + "/drive/v3/files/" + url.PathEscape(fileID)
	var meta struct{ Name, MimeType string }
	if err := w.call(ctx, http.MethodGet, base+"?supportsAllDrives=true&fields=name,mimeType", nil, "", &meta); err != nil {
		return "", "", false, err
	}
	var body string
	if ex, ok := exportMime[meta.MimeType]; ok {
		err = w.call(ctx, http.MethodGet, base+"/export?mimeType="+url.QueryEscape(ex), nil, "", &body)
	} else if strings.HasPrefix(meta.MimeType, "text/") || meta.MimeType == "application/json" {
		err = w.call(ctx, http.MethodGet, base+"?alt=media&supportsAllDrives=true", nil, "", &body)
	} else {
		return meta.Name, "", false, fmt.Errorf("unsupported file type %s (open it in Drive)", meta.MimeType)
	}
	if err != nil {
		return meta.Name, "", false, err
	}
	if len(body) > maxBytes {
		body, truncated = cutUTF8(body, maxBytes), true
	}
	return meta.Name, body, truncated, nil
}

func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n]
}

// MailSummary is one message in a search result.
type MailSummary struct {
	ID      string `json:"id"`
	From    string `json:"from"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	Date    string `json:"date"`
	Snippet string `json:"snippet"`
}

// GmailSearch runs a Gmail query (Gmail search syntax) and returns
// headers + snippet for each hit.
func (w *Workspace) GmailSearch(ctx context.Context, query string, limit int) ([]MailSummary, error) {
	if limit <= 0 || limit > 20 {
		limit = 10
	}
	base := or(w.GmailBase, "https://gmail.googleapis.com") + "/gmail/v1/users/me"
	v := url.Values{}
	v.Set("q", query)
	v.Set("maxResults", fmt.Sprint(limit))
	var list struct{ Messages []struct{ ID string } }
	if err := w.call(ctx, http.MethodGet, base+"/messages?"+v.Encode(), nil, "", &list); err != nil {
		return nil, err
	}
	out := make([]MailSummary, 0, len(list.Messages))
	for _, m := range list.Messages {
		var msg gmailMessage
		u := base + "/messages/" + url.PathEscape(m.ID) + "?format=metadata&metadataHeaders=From&metadataHeaders=To&metadataHeaders=Subject&metadataHeaders=Date"
		if err := w.call(ctx, http.MethodGet, u, nil, "", &msg); err != nil {
			return nil, err
		}
		s := MailSummary{ID: m.ID, Snippet: msg.Snippet}
		s.From, s.To, s.Subject, s.Date = msg.header("From"), msg.header("To"), msg.header("Subject"), msg.header("Date")
		out = append(out, s)
	}
	return out, nil
}

type gmailPart struct {
	MimeType string `json:"mimeType"`
	Body     struct {
		Data string `json:"data"`
	} `json:"body"`
	Parts []gmailPart `json:"parts"`
}

type gmailMessage struct {
	Snippet string `json:"snippet"`
	Payload struct {
		Headers []struct{ Name, Value string } `json:"headers"`
		gmailPart
	} `json:"payload"`
}

func (m *gmailMessage) header(name string) string {
	for _, h := range m.Payload.Headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

func findText(p gmailPart) string {
	if p.MimeType == "text/plain" && p.Body.Data != "" {
		b, err := base64.URLEncoding.DecodeString(p.Body.Data)
		if err != nil {
			b, _ = base64.RawURLEncoding.DecodeString(p.Body.Data)
		}
		return string(b)
	}
	for _, c := range p.Parts {
		if t := findText(c); t != "" {
			return t
		}
	}
	return ""
}

// GmailRead returns one message's headers and plain-text body.
func (w *Workspace) GmailRead(ctx context.Context, id string, maxBytes int) (MailSummary, string, bool, error) {
	if !driveIDRe.MatchString(id) {
		return MailSummary{}, "", false, errors.New("invalid message id")
	}
	if maxBytes <= 0 || maxBytes > 100_000 {
		maxBytes = 20_000
	}
	var msg gmailMessage
	u := or(w.GmailBase, "https://gmail.googleapis.com") + "/gmail/v1/users/me/messages/" + url.PathEscape(id) + "?format=full"
	if err := w.call(ctx, http.MethodGet, u, nil, "", &msg); err != nil {
		return MailSummary{}, "", false, err
	}
	s := MailSummary{ID: id, Snippet: msg.Snippet, From: msg.header("From"), To: msg.header("To"),
		Subject: msg.header("Subject"), Date: msg.header("Date")}
	body := findText(msg.Payload.gmailPart)
	if body == "" {
		body = msg.Snippet
	}
	truncated := false
	if len(body) > maxBytes {
		body, truncated = cutUTF8(body, maxBytes), true
	}
	return s, body, truncated, nil
}

// CreateDoc creates a Google Doc named title with the given plain-text
// (Markdown-ish) content in folderID ("" = My Drive root). Only
// drive.file is needed: the app owns what it creates.
func (w *Workspace) CreateDoc(ctx context.Context, folderID, title, content string) (DriveFile, error) {
	if strings.TrimSpace(title) == "" {
		return DriveFile{}, errors.New("title required")
	}
	meta := map[string]any{"name": title, "mimeType": "application/vnd.google-apps.document"}
	if folderID != "" {
		meta["parents"] = []string{folderID}
	}
	mb, _ := json.Marshal(meta)
	var buf bytes.Buffer
	const boundary = "omoikane-boundary-7f3a"
	fmt.Fprintf(&buf, "--%s\r\nContent-Type: application/json; charset=UTF-8\r\n\r\n%s\r\n", boundary, mb)
	fmt.Fprintf(&buf, "--%s\r\nContent-Type: text/markdown; charset=UTF-8\r\n\r\n%s\r\n--%s--\r\n", boundary, content, boundary)
	var f struct{ ID, Name, MimeType, ModifiedTime, WebViewLink string }
	u := or(w.DriveBase, "https://www.googleapis.com") + "/upload/drive/v3/files?uploadType=multipart&supportsAllDrives=true&fields=id,name,mimeType,modifiedTime,webViewLink"
	if err := w.call(ctx, http.MethodPost, u, &buf, "multipart/related; boundary="+boundary, &f); err != nil {
		return DriveFile{}, err
	}
	return DriveFile{ID: f.ID, Name: f.Name, MimeType: f.MimeType, ModifiedTime: f.ModifiedTime, WebViewLink: f.WebViewLink}, nil
}

// Slide is one slide of a generated deck: a title and body lines.
type Slide struct {
	Title string   `json:"title"`
	Body  []string `json:"body"`
	Notes string   `json:"notes,omitempty"`
}

// CreateSlides creates a Google Slides deck named title in folderID
// ("" = My Drive root) with one TITLE_AND_BODY slide per entry. Only
// drive.file is needed: the app owns the file it creates.
func (w *Workspace) CreateSlides(ctx context.Context, folderID, title string, slides []Slide) (DriveFile, error) {
	if strings.TrimSpace(title) == "" {
		return DriveFile{}, errors.New("title required")
	}
	if len(slides) == 0 || len(slides) > 40 {
		return DriveFile{}, errors.New("slides: 1..40 required")
	}
	meta := map[string]any{"name": title, "mimeType": "application/vnd.google-apps.presentation"}
	if folderID != "" {
		meta["parents"] = []string{folderID}
	}
	mb, _ := json.Marshal(meta)
	var f struct{ ID, Name, MimeType, ModifiedTime, WebViewLink string }
	u := or(w.DriveBase, "https://www.googleapis.com") + "/drive/v3/files?supportsAllDrives=true&fields=id,name,mimeType,modifiedTime,webViewLink"
	if err := w.call(ctx, http.MethodPost, u, bytes.NewReader(mb), "application/json", &f); err != nil {
		return DriveFile{}, err
	}
	slidesBase := or(w.SlidesBase, "https://slides.googleapis.com") + "/v1/presentations/" + url.PathEscape(f.ID)
	// The new deck starts with one blank title slide; replace it.
	var deck struct {
		Slides []struct {
			ObjectID string `json:"objectId"`
		} `json:"slides"`
	}
	if err := w.call(ctx, http.MethodGet, slidesBase+"?fields=slides.objectId", nil, "", &deck); err != nil {
		return DriveFile{}, err
	}
	var reqs []map[string]any
	for i, s := range slides {
		sid := fmt.Sprintf("omk_slide_%03d", i)
		tid, bid := sid+"_title", sid+"_body"
		reqs = append(reqs, map[string]any{"createSlide": map[string]any{
			"objectId":             sid,
			"insertionIndex":       i,
			"slideLayoutReference": map[string]any{"predefinedLayout": "TITLE_AND_BODY"},
			"placeholderIdMappings": []map[string]any{
				{"layoutPlaceholder": map[string]any{"type": "TITLE"}, "objectId": tid},
				{"layoutPlaceholder": map[string]any{"type": "BODY"}, "objectId": bid},
			},
		}})
		if t := strings.TrimSpace(s.Title); t != "" {
			reqs = append(reqs, map[string]any{"insertText": map[string]any{"objectId": tid, "text": t}})
		}
		if len(s.Body) > 0 {
			reqs = append(reqs, map[string]any{"insertText": map[string]any{"objectId": bid, "text": strings.Join(s.Body, "\n")}})
		}
	}
	for _, old := range deck.Slides {
		reqs = append(reqs, map[string]any{"deleteObject": map[string]any{"objectId": old.ObjectID}})
	}
	rb, _ := json.Marshal(map[string]any{"requests": reqs})
	if err := w.call(ctx, http.MethodPost, slidesBase+":batchUpdate", bytes.NewReader(rb), "application/json", nil); err != nil {
		return DriveFile{}, err
	}
	return DriveFile{ID: f.ID, Name: f.Name, MimeType: f.MimeType, ModifiedTime: f.ModifiedTime, WebViewLink: f.WebViewLink}, nil
}
