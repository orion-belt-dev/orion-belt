package chatops

import (
	"fmt"
	"html/template"
	"log"
	"net/http"
)

// magicPage is a minimal, self-contained HTML page (no external assets)
// suitable for viewing inside a chat app's in-app browser on a phone. The
// form has no action, so it posts back to the link it was opened from.
var magicPage = template.Must(template.New("magic").Parse(`<!doctype html>
<html>
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<style>
body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
       display: flex; align-items: center; justify-content: center; min-height: 100vh;
       margin: 0; background: #f5f5f5; color: #1a1a1a; }
.card { background: #fff; border-radius: 12px; padding: 32px 24px; max-width: 420px;
        text-align: center; box-shadow: 0 2px 12px rgba(0,0,0,0.08); }
h1 { font-size: 18px; margin: 0 0 8px; }
p { font-size: 14px; color: #555; margin: 0; }
button { font: inherit; margin-top: 20px; padding: 10px 24px; border: 0; border-radius: 8px;
         background: #1a1a1a; color: #fff; cursor: pointer; }
</style>
</head>
<body>
<div class="card">
<h1>{{.Title}}</h1>
<p>{{.Message}}</p>
{{if .Button}}<form method="post"><button type="submit">{{.Button}}</button></form>
{{end}}</div>
</body>
</html>`))

func htmlPage(w http.ResponseWriter, status int, title, message, button string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	if err := magicPage.Execute(w, struct{ Title, Message, Button string }{title, message, button}); err != nil {
		log.Printf("[ChatOpsPlugin] write page: %v", err)
	}
}

// handleMagicLink handles both /approve and /deny: parse+verify the signed
// token and reject expired/malformed/tampered ones. A GET only shows a
// confirmation page, because link previews and scanners open links too; the
// POST its button sends calls the core approve/reject API. The core refuses a
// request that is already decided, so a link works once.
func (p *ChatOpsPlugin) handleMagicLink(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := r.URL.Query().Get("token")
		if token == "" {
			htmlPage(w, http.StatusBadRequest, "Invalid link", "Missing token.", "")
			return
		}

		claims, err := verifyMagicLink(p.cfg.ApprovalSecret, token)
		if err != nil {
			log.Printf("[ChatOpsPlugin] magic link verification failed: %v", err)
			htmlPage(w, http.StatusBadRequest, "Invalid or expired link", err.Error(), "")
			return
		}
		if claims.Action != action {
			htmlPage(w, http.StatusBadRequest, "Invalid link", "This link does not match the requested action.", "")
			return
		}

		if r.Method != http.MethodPost {
			title, button := "Approve access request?", "Approve"
			if action == "deny" {
				title, button = "Deny access request?", "Deny"
			}
			htmlPage(w, http.StatusOK, title, "Request "+claims.RequestID, button)
			return
		}

		if err := p.api.resolveAction(r.Context(), claims.RequestID, action); err != nil {
			log.Printf("[ChatOpsPlugin] %s failed for request %s: %v", action, claims.RequestID, err)
			htmlPage(w, http.StatusOK, "Action failed", fmt.Sprintf("Failed to %s request: %v", action, err), "")
			return
		}

		verb := "approved"
		if action == "deny" {
			verb = "denied"
		}
		htmlPage(w, http.StatusOK, "Success", fmt.Sprintf("Access request %s.", verb), "")
	}
}
