package api

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-pdf/fpdf"
)

func newMeasurePDF() *fpdf.Fpdf {
	pdf := fpdf.New("L", "mm", "A4", "")
	pdf.SetFont("Helvetica", "", pdfBodySize)
	return pdf
}

// A UUID wider than its column is split into lines that each fit, and no
// character is lost.
func TestWrapPDFText_BreaksLongIDsWithinWidth(t *testing.T) {
	pdf := newMeasurePDF()
	id := "31061486-b93f-44b0-9392-b10caad98a28"
	const w = 20.0
	lines := wrapPDFText(pdf, id, w)
	if len(lines) < 2 {
		t.Fatalf("want the id split, got %q", lines)
	}
	for _, l := range lines {
		if got := pdf.GetStringWidth(l); got > w {
			t.Errorf("line %q is %.1fmm, wider than %.1fmm", l, got, w)
		}
	}
	if strings.Join(lines, "") != id {
		t.Errorf("lines %q do not rejoin to %q", lines, id)
	}
	if !strings.HasSuffix(lines[0], "-") {
		t.Errorf("first break %q should follow a hyphen", lines[0])
	}
}

func TestWrapPDFText_SplitsAtSpaces(t *testing.T) {
	pdf := newMeasurePDF()
	lines := wrapPDFText(pdf, "rotate the payment gateway certificate", 25)
	if len(lines) < 2 {
		t.Fatalf("want several lines, got %q", lines)
	}
	if strings.Join(lines, " ") != "rotate the payment gateway certificate" {
		t.Errorf("words changed: %q", lines)
	}
	if got := wrapPDFText(pdf, "  ", 25); len(got) != 1 || got[0] != "" {
		t.Errorf("blank value = %q, want one empty line", got)
	}
}

// Columns fill the printable width exactly, and a status or timestamp
// column is wide enough for its longest word, even with eleven columns.
func TestPDFColumnWidths_FillPageAndKeepWordsWhole(t *testing.T) {
	pdf := newMeasurePDF()
	cols := []pdfColumn{{Label: "Event ID", Kind: pdfID}, {Label: "Time (UTC)", Kind: pdfTime}, {Label: "Status", Kind: pdfEnum}, {Label: "Reason"}}
	for len(cols) < 11 {
		cols = append(cols, pdfColumn{Label: fmt.Sprintf("Extra %d", len(cols)), Kind: pdfID})
	}
	row := make([]string, len(cols))
	row[0] = "31061486-b93f-44b0-9392-b10caad98a28"
	row[1] = "2026-11-29 10:10:50"
	row[2] = "Completed"
	row[3] = strings.Repeat("a long reason for access ", 6)
	for i := 4; i < len(row); i++ {
		row[i] = "access_request:incident-review-2026-11-29-payments-gateway"
	}
	labels := make([]string, len(cols))
	for i, c := range cols {
		labels[i] = c.Label
	}
	widths := pdfColumnWidths(pdf, cols, labels, [][]string{row})
	sum := 0.0
	for _, w := range widths {
		sum += w
	}
	if diff := sum - pdfContentW; diff > 0.01 || diff < -0.01 {
		t.Errorf("widths sum to %.2fmm, want %.2fmm", sum, pdfContentW)
	}
	pdf.SetFont("Helvetica", "", pdfBodySize)
	for _, i := range []int{1, 2} {
		if need := pdf.GetStringWidth(row[i]) + 2*pdfCellPadX; widths[i] < need {
			t.Errorf("column %q is %.1fmm, needs %.1fmm for %q", cols[i].Label, widths[i], need, row[i])
		}
	}
}

// With little content the columns stretch to fill the page.
func TestPDFColumnWidths_StretchShortContent(t *testing.T) {
	pdf := newMeasurePDF()
	cols := []pdfColumn{{Label: "User"}, {Label: "Status", Kind: pdfEnum}}
	widths := pdfColumnWidths(pdf, cols, []string{"User", "Status"}, [][]string{{"bob", "Opened"}})
	if diff := widths[0] + widths[1] - pdfContentW; diff > 0.01 || diff < -0.01 {
		t.Errorf("widths %v do not fill %.1fmm", widths, pdfContentW)
	}
}

func TestFormatPDFValue(t *testing.T) {
	cases := []struct {
		kind pdfColumnKind
		in   string
		want string
	}{
		{pdfTime, "2026-11-29T10:10:50Z", "2026-11-29 10:10:50"},
		{pdfTime, "2026-11-29T11:10:50+01:00", "2026-11-29 10:10:50"},
		{pdfTime, "not a time", "not a time"},
		{pdfEnum, "access_request", "Access request"},
		{pdfEnum, "rdp_session", "RDP session"},
		{pdfEnum, "k8s_session", "Kubernetes session"},
		{pdfEnum, "COMPLETED", "Completed"},
		{pdfEnum, "time-boxed", "Time-boxed"},
		{pdfBool, "true", "Yes"},
		{pdfBool, "false", "No"},
		{pdfBool, "maybe", "maybe"},
		{pdfID, "role:admin", "role:admin"},
		{pdfText, "  ", ""},
	}
	for _, c := range cases {
		if got := formatPDFValue(c.kind, c.in); got != c.want {
			t.Errorf("formatPDFValue(%d, %q) = %q, want %q", c.kind, c.in, got, c.want)
		}
	}
	if got := humanizeCode("__"); got != "__" {
		t.Errorf("humanizeCode(__) = %q", got)
	}
}

func TestPDFFilterMeta(t *testing.T) {
	meta := pdfFilterMeta(map[string]string{
		"from": "2026-10-30T00:00:00Z", "to": "2026-11-29T23:59:59Z",
		"q": "deploy", "status": "active", "user_id": "u-1",
	})
	want := []pdfMeta{
		{"Period (UTC)", "30 Oct 2026 00:00 to 29 Nov 2026 23:59"},
		{"Search", "deploy"},
		{"Status", "active"},
	}
	if fmt.Sprint(meta) != fmt.Sprint(want) {
		t.Errorf("meta = %v, want %v", meta, want)
	}
	single := []struct {
		in   map[string]string
		want pdfMeta
	}{
		{map[string]string{"as_of": "2026-11-29T10:00:00Z"}, pdfMeta{"As of (UTC)", "29 Nov 2026 10:00"}},
		{map[string]string{"from": "2026-11-29T10:00:00Z"}, pdfMeta{"From (UTC)", "29 Nov 2026 10:00"}},
		{map[string]string{"to": "yesterday"}, pdfMeta{"Until (UTC)", "yesterday"}},
	}
	for _, c := range single {
		if got := pdfFilterMeta(c.in); len(got) != 1 || got[0] != c.want {
			t.Errorf("pdfFilterMeta(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestComplianceSummary(t *testing.T) {
	soc := &complianceReport{Type: reportTypeSOC2Access, Columns: []string{"event_type", "authorization"}}
	if got := complianceSummary(soc); got != "0 sessions and 0 access requests in this period." {
		t.Errorf("empty soc2 = %q", got)
	}
	soc.Rows = [][]string{{"session", authzRole}, {"access_request", authzAccessRequest}}
	if got := complianceSummary(soc); got != "1 session and 1 access request in this period. Every session is matched to an approval, a grant or a role." {
		t.Errorf("soc2 = %q", got)
	}
	soc.Rows = append(soc.Rows, []string{"rdp_session", authzUnresolved})
	if got := complianceSummary(soc); !strings.HasSuffix(got, "1 session has no matching approval, grant or role and is highlighted below.") {
		t.Errorf("soc2 one unresolved = %q", got)
	}
	soc.Rows = append(soc.Rows, []string{"session", authzUnresolved})
	if got := complianceSummary(soc); !strings.HasSuffix(got, "2 sessions have no matching approval, grant or role and are highlighted below.") {
		t.Errorf("soc2 unresolved = %q", got)
	}

	iso := &complianceReport{Type: reportTypeISOReview, Columns: []string{"kind"}, Rows: [][]string{{"standing"}, {"time-boxed"}, {"time-boxed"}}}
	if got := complianceSummary(iso); got != "3 grants in force: 1 standing, 2 time-boxed." {
		t.Errorf("iso = %q", got)
	}
	pci := &complianceReport{Type: reportTypePCIAdmin, Columns: []string{"privileged", "recording_available"}, Rows: [][]string{{"true", "true"}, {"false", "true"}, {"false"}}}
	if got := complianceSummary(pci); got != "3 sessions on PCI targets in this period: 1 as a privileged account, 2 with a recording." {
		t.Errorf("pci = %q", got)
	}
	if got := complianceSummary(&complianceReport{Type: "other"}); got != "" {
		t.Errorf("unknown type = %q", got)
	}
}

func pdfPageCount(b []byte) int { return bytes.Count(b, []byte("/Type /Page\n")) }

// Long reports continue onto more pages; an empty one is a single page.
func TestRenderReportPDF_Pages(t *testing.T) {
	gen := time.Date(2026, 11, 29, 10, 13, 32, 0, time.UTC)
	doc := pdfReport{
		Title:       "Access Report (SOC 2)",
		Description: "Every session in the period.",
		Meta:        []pdfMeta{{"Records", "0"}},
		Summary:     "0 sessions.",
		Notice:      "incomplete",
		Columns:     []pdfColumn{{Label: "Event ID", Kind: pdfID}, {Label: "User"}, {Label: "Flagged", Flag: func(v string) bool { return v == "x" }}},
		Empty:       "No records in this period.",
	}
	empty, err := renderReportPDF(doc, gen)
	if err != nil || !bytes.HasPrefix(empty, []byte("%PDF")) {
		t.Fatalf("empty report: %v", err)
	}
	if n := pdfPageCount(empty); n != 1 {
		t.Errorf("empty report has %d pages, want 1", n)
	}
	for i := 0; i < 200; i++ {
		doc.Rows = append(doc.Rows, []string{fmt.Sprintf("31061486-b93f-44b0-9392-%012d", i), "jürgen", "x"})
	}
	doc.Rows = append(doc.Rows, []string{"short-row"})
	full, err := renderReportPDF(doc, gen)
	if err != nil {
		t.Fatal(err)
	}
	if n := pdfPageCount(full); n < 3 {
		t.Errorf("201 rows fit on %d pages, want at least 3", n)
	}
}

func TestFormatAuditMetadata(t *testing.T) {
	got := formatAuditMetadata(map[string]interface{}{"os": "debian", "ssh_ca": true, "agent_name": "dell", "x": nil})
	if got != "agent_name: dell; os: debian; ssh_ca: true; x: none" {
		t.Errorf("got %q", got)
	}
	if got := formatAuditMetadata(nil); got != "" {
		t.Errorf("nil metadata = %q", got)
	}
}

// The exported SOC 2 row that used to overlap renders, with an unknown
// column and the truncation notice, and session reports use the same layout.
func TestRenderCompliancePDFAndSessionPDF(t *testing.T) {
	gen := time.Date(2026, 11, 29, 10, 13, 32, 0, time.UTC)
	r := &complianceReport{
		Type: reportTypeSOC2Access, Title: "Orion Belt Access Report (SOC 2)", Truncated: true,
		Filters: rangeFilters(gen.Add(-30*24*time.Hour), gen),
		Columns: []string{"event_type", "event_id", "timestamp", "actor", "authorization", "new_column"},
		Rows:    [][]string{{"session", "31061486-b93f-44b0-9392-b10caad98a28", "2026-11-29T10:10:50Z", "admin", "role", "x"}},
	}
	if b, err := renderCompliancePDF(r, gen); err != nil || !bytes.HasPrefix(b, []byte("%PDF")) {
		t.Fatalf("renderCompliancePDF: %v", err)
	}
	rows := []sessionReportRow{{ID: "s1", Username: "alice", Machine: "web-01", RemoteUser: "root", Source: "ssh",
		StartTime: "2026-11-29T10:10:50Z", Status: "completed"}}
	if b, err := renderSessionPDF(rows, map[string]string{"status": "completed"}, gen); err != nil || !bytes.HasPrefix(b, []byte("%PDF")) {
		t.Fatalf("renderSessionPDF: %v", err)
	}
}
