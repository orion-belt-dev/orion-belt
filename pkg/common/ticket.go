package common

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// MaxTicketRefLength bounds a change-ticket reference on an access request.
const MaxTicketRefLength = 128

// maxTicketPatternLength bounds the admin-supplied pattern; RE2 has no
// catastrophic backtracking, but there is no reason for a long one.
const maxTicketPatternLength = 256

// TicketPlaceholder is replaced by the ticket reference in
// TicketPolicy.URLTemplate.
const TicketPlaceholder = "{ticket}"

// TicketPolicy decides whether access requests must name a change ticket
// (a Jira or ServiceNow key, say) so each grant can be traced to a
// change-management record.
type TicketPolicy struct {
	// Required rejects access requests that name no ticket.
	Required bool `json:"required"`
	// Pattern is a regular expression (RE2) the whole reference must match,
	// e.g. ^[A-Z][A-Z0-9]+-[0-9]+$ for Jira keys. Empty accepts any
	// reference.
	Pattern string `json:"pattern,omitempty"`
	// URLTemplate links a reference to its ticket, with {ticket} standing
	// for the reference, e.g. https://example.atlassian.net/browse/{ticket}.
	URLTemplate string `json:"url_template,omitempty"`

	UpdatedAt time.Time `json:"updated_at,omitzero"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}

// Validate reports whether the policy can be saved.
func (p *TicketPolicy) Validate() error {
	p.Pattern = strings.TrimSpace(p.Pattern)
	p.URLTemplate = strings.TrimSpace(p.URLTemplate)
	if len(p.Pattern) > maxTicketPatternLength {
		return fmt.Errorf("pattern must be at most %d characters", maxTicketPatternLength)
	}
	if p.Pattern != "" {
		if _, err := compileTicketPattern(p.Pattern); err != nil {
			return fmt.Errorf("pattern is not a valid regular expression: %v", err)
		}
	}
	if p.URLTemplate != "" {
		if !strings.Contains(p.URLTemplate, TicketPlaceholder) {
			return fmt.Errorf("url_template must contain %s", TicketPlaceholder)
		}
		u, err := url.Parse(strings.ReplaceAll(p.URLTemplate, TicketPlaceholder, "X-1"))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return errors.New("url_template must be an http or https URL")
		}
	}
	return nil
}

// compileTicketPattern anchors pattern so it must match the whole reference.
func compileTicketPattern(pattern string) (*regexp.Regexp, error) {
	return regexp.Compile(`^(?:` + pattern + `)$`)
}

// NormalizeTicketRef trims surrounding space from a reference.
func NormalizeTicketRef(ref string) string {
	return strings.TrimSpace(ref)
}

// CheckTicketRef reports whether ref is acceptable on a new access request
// under p. A nil policy accepts any reference, including none. ref must
// already be normalized.
func (p *TicketPolicy) CheckTicketRef(ref string) error {
	if len(ref) > MaxTicketRefLength {
		return fmt.Errorf("ticket_ref must be at most %d characters", MaxTicketRefLength)
	}
	for _, r := range ref {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return errors.New("ticket_ref must not contain spaces or control characters")
		}
	}
	if p == nil {
		return nil
	}
	if ref == "" {
		if p.Required {
			return errors.New("a ticket reference (ticket_ref) is required for access requests")
		}
		return nil
	}
	if p.Pattern != "" {
		re, err := compileTicketPattern(p.Pattern)
		if err != nil {
			// A stored pattern was validated on save; refuse rather than
			// accept anything if it no longer compiles.
			return fmt.Errorf("ticket policy pattern is invalid: %v", err)
		}
		if !re.MatchString(ref) {
			return fmt.Errorf("ticket_ref %q does not match the required format %s", ref, p.Pattern)
		}
	}
	return nil
}

// TicketURL returns the link for ref, or "" when there is no template or no
// reference.
func (p *TicketPolicy) TicketURL(ref string) string {
	if p == nil || p.URLTemplate == "" || ref == "" {
		return ""
	}
	return strings.ReplaceAll(p.URLTemplate, TicketPlaceholder, url.PathEscape(ref))
}
