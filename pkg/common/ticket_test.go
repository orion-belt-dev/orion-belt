package common

import (
	"strings"
	"testing"
)

func TestTicketPolicyValidate(t *testing.T) {
	ok := []TicketPolicy{
		{},
		{Required: true},
		{Pattern: ` [A-Z]+-[0-9]+ `, URLTemplate: " https://jira.example.com/browse/{ticket} "},
		{URLTemplate: "http://sn.local/nav_to.do?uri=change_request.do?number={ticket}"},
	}
	for _, p := range ok {
		if err := p.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v", p, err)
		}
	}
	p := TicketPolicy{Pattern: "  X-1 ", URLTemplate: " https://x/{ticket} "}
	_ = p.Validate()
	if p.Pattern != "X-1" || p.URLTemplate != "https://x/{ticket}" {
		t.Fatalf("Validate did not trim: %+v", p)
	}

	bad := []TicketPolicy{
		{Pattern: "(unclosed"},
		{Pattern: strings.Repeat("a", maxTicketPatternLength+1)},
		{URLTemplate: "https://jira.example.com/browse/"},
		{URLTemplate: "ftp://x/{ticket}"},
		{URLTemplate: "{ticket}"},
	}
	for _, p := range bad {
		if err := p.Validate(); err == nil {
			t.Errorf("Validate(%+v) accepted", p)
		}
	}
}

func TestCheckTicketRef(t *testing.T) {
	var none *TicketPolicy
	if err := none.CheckTicketRef(""); err != nil {
		t.Fatalf("nil policy refused an empty ref: %v", err)
	}
	if err := none.CheckTicketRef("anything-goes/1"); err != nil {
		t.Fatalf("nil policy refused a ref: %v", err)
	}
	for _, junk := range []string{"two words", "tab\there", "nul\x00", strings.Repeat("x", MaxTicketRefLength+1)} {
		if err := none.CheckTicketRef(junk); err == nil {
			t.Errorf("accepted %q", junk)
		}
	}

	required := &TicketPolicy{Required: true}
	if err := required.CheckTicketRef(""); err == nil {
		t.Fatal("required policy accepted no ticket")
	}
	if err := (&TicketPolicy{}).CheckTicketRef(""); err != nil {
		t.Fatalf("optional policy refused no ticket: %v", err)
	}

	jira := &TicketPolicy{Required: true, Pattern: `[A-Z][A-Z0-9]+-[0-9]+`}
	for ref, want := range map[string]bool{"OPS-12": true, "ops-12": false, "OPS-12x": false, "xOPS-12": false} {
		if err := jira.CheckTicketRef(ref); (err == nil) != want {
			t.Errorf("CheckTicketRef(%q) = %v, want ok=%v", ref, err, want)
		}
	}
	// Alternation stays inside the anchors.
	alt := &TicketPolicy{Pattern: `CHG[0-9]+|INC[0-9]+`}
	if err := alt.CheckTicketRef("CHG1-junk"); err == nil {
		t.Fatal("alternation escaped the anchors")
	}

	broken := &TicketPolicy{Pattern: "(unclosed"}
	if err := broken.CheckTicketRef("X-1"); err == nil {
		t.Fatal("an invalid stored pattern accepted a ref")
	}
}

func TestTicketURL(t *testing.T) {
	p := &TicketPolicy{URLTemplate: "https://jira.example.com/browse/{ticket}"}
	if got := p.TicketURL("OPS-1"); got != "https://jira.example.com/browse/OPS-1" {
		t.Fatalf("got %q", got)
	}
	if got := p.TicketURL("a/b"); got != "https://jira.example.com/browse/a%2Fb" {
		t.Fatalf("not escaped: %q", got)
	}
	if p.TicketURL("") != "" || (&TicketPolicy{}).TicketURL("X") != "" {
		t.Fatal("empty inputs must give no link")
	}
	var none *TicketPolicy
	if none.TicketURL("X") != "" {
		t.Fatal("nil policy gave a link")
	}
	if NormalizeTicketRef("  X-1\n") != "X-1" {
		t.Fatal("NormalizeTicketRef")
	}
}
