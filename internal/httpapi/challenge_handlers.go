package httpapi

import (
	"errors"
	"html/template"
	"net/http"
	"strconv"

	"github.com/yentencoin/Yenten-Explorer-Go/internal/captcha"
)

// renderChallenge issues a challenge and renders the challenge page.
func (s *Server) renderChallenge(w http.ResponseWriter, r *http.Request, status int) {
	if s.captcha == nil {
		http.Error(w, "verification unavailable", http.StatusServiceUnavailable)
		return
	}
	ip := s.clientIP(r)
	issue, err := s.captcha.IssueFor(ip)
	if err != nil {
		http.Error(w, "cannot issue challenge", http.StatusInternalServerError)
		return
	}
	d := s.baseData("Verification Required", true)
	d.ChallengeID = issue.ID
	d.Prompt = issue.Prompt
	// target SVG from the correct option
	d.TargetSVG = template.HTML(captcha.SVGPath(targetKind(issue)))
	d.Options = make([]challengeOption, len(issue.Options))
	for i, o := range issue.Options {
		d.Options[i] = challengeOption{Index: i, Label: o.Label, SVG: template.HTML(captcha.SVGPath(o.Shape.Kind))}
	}
	s.logger.Info("http: captcha shown", "client_ip", ip, "path", r.URL.Path, "status", status)
	s.render(w, status, "challenge", d)
}

// targetKind returns the target shape kind for rendering.
func targetKind(issue *captcha.Issue) string {
	// The target is the first shape kind; options include it.
	// We look for the matching option to derive the kind from Issue.
	return issueTargetKind(issue)
}

// handleChallenge serves a challenge page on demand.
func (s *Server) handleChallenge(w http.ResponseWriter, r *http.Request) {
	s.renderChallenge(w, r, http.StatusOK)
}

// handleChallengeVerify checks an answer and sets the elevation cookie.
func (s *Server) handleChallengeVerify(w http.ResponseWriter, r *http.Request) {
	if s.captcha == nil {
		http.Error(w, "verification unavailable", http.StatusServiceUnavailable)
		return
	}
	// Bound the request body to prevent abuse of form parsing.
	maxBody := s.cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 1 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	id := r.PostFormValue("id")
	answerStr := r.PostFormValue("answer")
	answer, err := strconv.Atoi(answerStr)
	if err != nil || id == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ip := s.clientIP(r)
	token, ok, remaining := s.captcha.VerifyFor(id, answer, ip)
	if !ok {
		// Invalid/expired: do not elevate. Provide a fresh challenge or 429.
		w.Header().Set("Retry-After", "2")
		if remaining <= 0 {
			// Exhausted: issue a brand new challenge.
			s.renderChallenge(w, r, http.StatusTooManyRequests)
			return
		}
		// Re-render a new challenge with a notice.
		s.renderChallengeWithNotice(w, r, http.StatusBadRequest, "Incorrect. Please try the new task.")
		return
	}
	s.esc.clearPending(ip)
	http.SetCookie(w, &http.Cookie{
		Name:     "explorer_elev",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.captcha.CookieTTL().Seconds()),
	})
	// Redirect back to home after successful verification.
	w.Header().Set("Location", "/")
	w.WriteHeader(http.StatusSeeOther)
}

func (s *Server) renderChallengeWithNotice(w http.ResponseWriter, r *http.Request, status int, notice string) {
	ip := s.clientIP(r)
	issue, err := s.captcha.IssueFor(ip)
	if err != nil {
		http.Error(w, "cannot issue challenge", http.StatusInternalServerError)
		return
	}
	d := s.baseData("Verification Required", true)
	d.Error = notice
	d.ChallengeID = issue.ID
	d.Prompt = issue.Prompt
	d.TargetSVG = template.HTML(captcha.SVGPath(issueTargetKind(issue)))
	d.Options = make([]challengeOption, len(issue.Options))
	for i, o := range issue.Options {
		d.Options[i] = challengeOption{Index: i, Label: o.Label, SVG: template.HTML(captcha.SVGPath(o.Shape.Kind))}
	}
	s.logger.Info("http: captcha shown", "client_ip", ip, "path", r.URL.Path, "status", status)
	s.render(w, status, "challenge", d)
}
