package api

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"
)

// PDF reports are read by people who were not in the console: auditors,
// reviewers, whoever the export is attached to. Every value is printed in
// full (cells wrap instead of truncating or spilling into the next column),
// column widths follow their content, and each page repeats the table header
// and says which page of how many it is.

// pdfColumnKind decides how a raw report value is printed.
type pdfColumnKind int

const (
	pdfText pdfColumnKind = iota
	pdfID                 // identifiers: printed as-is, may break mid-token
	pdfTime               // RFC 3339 timestamps, printed in UTC without the T/Z
	pdfEnum               // snake_case codes, printed as words
	pdfBool               // "true"/"false", printed as Yes/No
)

type pdfColumn struct {
	Label string
	Kind  pdfColumnKind
	// Flag, when set, returns true for values printed in the alert colour.
	Flag func(string) bool
}

type pdfMeta struct {
	Label, Value string
}

// pdfReport is everything one PDF page set shows, independent of the report.
type pdfReport struct {
	Title       string
	Description string
	Meta        []pdfMeta
	Summary     string
	Notice      string // shown in the alert colour above the table
	Columns     []pdfColumn
	Rows        [][]string
	Empty       string
}

// A4 landscape, in mm.
const (
	pdfPageW       = 297.0
	pdfPageH       = 210.0
	pdfMargin      = 12.0
	pdfBottom      = 16.0 // room for the footer
	pdfContentW    = pdfPageW - 2*pdfMargin
	pdfCellPadX    = 1.8
	pdfCellPadY    = 1.5
	pdfBodySize    = 7.5
	pdfLineH       = 3.4
	pdfMaxColW     = 72.0
	pdfMinColW     = 13.0
	pdfMaxWordW    = 34.0 // a longer word may still break
	pdfHeaderSize  = 7.5
	pdfHeaderLineH = 3.4
)

type pdfRGB struct{ r, g, b int }

var (
	pdfInk     = pdfRGB{8, 17, 31}
	pdfMuted   = pdfRGB{86, 101, 123}
	pdfAccent  = pdfRGB{13, 91, 209}
	pdfRule    = pdfRGB{215, 225, 238}
	pdfHeadBG  = pdfRGB{238, 243, 249}
	pdfZebra   = pdfRGB{247, 249, 252}
	pdfAlert   = pdfRGB{185, 28, 28}
	pdfAlertBG = pdfRGB{254, 242, 242}
)

func setText(pdf *fpdf.Fpdf, c pdfRGB) { pdf.SetTextColor(c.r, c.g, c.b) }
func setFill(pdf *fpdf.Fpdf, c pdfRGB) { pdf.SetFillColor(c.r, c.g, c.b) }
func setDraw(pdf *fpdf.Fpdf, c pdfRGB) { pdf.SetDrawColor(c.r, c.g, c.b) }

// renderReportPDF lays out r on A4 landscape pages.
func renderReportPDF(r pdfReport, generatedAt time.Time) ([]byte, error) {
	pdf := fpdf.New("L", "mm", "A4", "")
	pdf.SetMargins(pdfMargin, pdfMargin, pdfMargin)
	pdf.SetAutoPageBreak(false, pdfBottom)
	pdf.SetTitle(r.Title, true)
	pdf.SetCreator("Orion Belt", true)
	pdf.AliasNbPages("{nb}")
	// The core fonts are Latin-1; translate so names with accents print
	// instead of turning into mojibake.
	tr := pdf.UnicodeTranslatorFromDescriptor("")

	generated := generatedAt.UTC().Format("2 Jan 2006 15:04") + " UTC"
	pdf.SetFooterFunc(func() {
		pdf.SetY(pdfPageH - pdfBottom + 5)
		setDraw(pdf, pdfRule)
		pdf.SetLineWidth(0.2)
		pdf.Line(pdfMargin, pdf.GetY(), pdfPageW-pdfMargin, pdf.GetY())
		pdf.Ln(1.5)
		pdf.SetFont("Helvetica", "", 7)
		setText(pdf, pdfMuted)
		pdf.CellFormat(pdfContentW/2, 4, tr(r.Title+", generated "+generated), "", 0, "L", false, 0, "")
		pdf.CellFormat(pdfContentW/2, 4, fmt.Sprintf("Page %d of {nb}", pdf.PageNo()), "", 0, "R", false, 0, "")
	})

	pdf.AddPage()
	writePDFTitleBlock(pdf, tr, r)

	cells := make([][]string, len(r.Rows))
	for i, row := range r.Rows {
		cells[i] = make([]string, len(r.Columns))
		for j := range r.Columns {
			if j < len(row) {
				cells[i][j] = tr(formatPDFValue(r.Columns[j].Kind, row[j]))
			}
		}
	}
	labels := make([]string, len(r.Columns))
	for i, c := range r.Columns {
		labels[i] = tr(c.Label)
	}
	widths := pdfColumnWidths(pdf, r.Columns, labels, cells)

	writeTableHeader(pdf, labels, widths)
	if len(cells) == 0 {
		pdf.SetFont("Helvetica", "", 9)
		setText(pdf, pdfMuted)
		pdf.Ln(3)
		pdf.CellFormat(pdfContentW, 6, tr(r.Empty), "", 1, "L", false, 0, "")
	}
	for i, row := range cells {
		pdf.SetFont("Helvetica", "", pdfBodySize)
		lines := make([][]string, len(row))
		height := 0
		for j, v := range row {
			lines[j] = wrapPDFText(pdf, v, widths[j]-2*pdfCellPadX)
			height = max(height, len(lines[j]))
		}
		rowH := float64(height)*pdfLineH + 2*pdfCellPadY
		if pdf.GetY()+rowH > pdfPageH-pdfBottom {
			pdf.AddPage()
			writeTableHeader(pdf, labels, widths)
			pdf.SetFont("Helvetica", "", pdfBodySize)
		}
		y := pdf.GetY()
		if i%2 == 1 {
			setFill(pdf, pdfZebra)
			pdf.Rect(pdfMargin, y, pdfContentW, rowH, "F")
		}
		x := pdfMargin
		for j, ls := range lines {
			flagged := r.Columns[j].Flag != nil && j < len(r.Rows[i]) && r.Columns[j].Flag(r.Rows[i][j])
			if flagged {
				setFill(pdf, pdfAlertBG)
				pdf.Rect(x, y, widths[j], rowH, "F")
				setText(pdf, pdfAlert)
				pdf.SetFont("Helvetica", "B", pdfBodySize)
			} else {
				setText(pdf, pdfInk)
				pdf.SetFont("Helvetica", "", pdfBodySize)
			}
			for k, l := range ls {
				pdf.SetXY(x+pdfCellPadX, y+pdfCellPadY+float64(k)*pdfLineH)
				pdf.CellFormat(widths[j]-2*pdfCellPadX, pdfLineH, l, "", 0, "L", false, 0, "")
			}
			x += widths[j]
		}
		setDraw(pdf, pdfRule)
		pdf.SetLineWidth(0.15)
		pdf.Line(pdfMargin, y+rowH, pdfPageW-pdfMargin, y+rowH)
		pdf.SetXY(pdfMargin, y+rowH)
	}

	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func writePDFTitleBlock(pdf *fpdf.Fpdf, tr func(string) string, r pdfReport) {
	setFill(pdf, pdfAccent)
	pdf.Rect(pdfMargin, pdfMargin, 14, 1.2, "F")
	pdf.SetY(pdfMargin + 4)

	pdf.SetFont("Helvetica", "B", 9)
	setText(pdf, pdfAccent)
	pdf.CellFormat(0, 5, "Orion Belt", "", 1, "L", false, 0, "")
	pdf.SetFont("Helvetica", "B", 17)
	setText(pdf, pdfInk)
	pdf.CellFormat(0, 9, tr(r.Title), "", 1, "L", false, 0, "")
	if r.Description != "" {
		pdf.SetFont("Helvetica", "", 9)
		setText(pdf, pdfMuted)
		pdf.MultiCell(pdfContentW*0.7, 4.4, tr(r.Description), "", "L", false)
	}
	pdf.Ln(4)

	// Report facts in one row, each a small label over its value.
	if len(r.Meta) > 0 {
		top := pdf.GetY()
		setDraw(pdf, pdfRule)
		pdf.SetLineWidth(0.2)
		pdf.Line(pdfMargin, top, pdfPageW-pdfMargin, top)
		x := pdfMargin
		for i, m := range r.Meta {
			pdf.SetFont("Helvetica", "B", 9.5)
			w := pdf.GetStringWidth(tr(m.Value)) + 10
			pdf.SetFont("Helvetica", "", 7)
			w = max(w, pdf.GetStringWidth(tr(m.Label))+10, 28)
			if i > 0 {
				pdf.Line(x, top+2.5, x, top+12.5)
			}
			pad := 0.0
			if i > 0 {
				pad = 4
			}
			pdf.SetXY(x+pad, top+2.5)
			setText(pdf, pdfMuted)
			pdf.CellFormat(w, 4, tr(m.Label), "", 0, "L", false, 0, "")
			pdf.SetXY(x+pad, top+7)
			pdf.SetFont("Helvetica", "B", 9.5)
			setText(pdf, pdfInk)
			pdf.CellFormat(w, 5, tr(m.Value), "", 0, "L", false, 0, "")
			x += w + pad
		}
		pdf.Line(pdfMargin, top+15, pdfPageW-pdfMargin, top+15)
		pdf.SetXY(pdfMargin, top+18)
	}

	if r.Summary != "" {
		pdf.SetFont("Helvetica", "", 9)
		setText(pdf, pdfInk)
		pdf.MultiCell(pdfContentW, 4.6, tr(r.Summary), "", "L", false)
		pdf.Ln(1)
	}
	if r.Notice != "" {
		pdf.SetFont("Helvetica", "B", 9)
		setText(pdf, pdfAlert)
		pdf.MultiCell(pdfContentW, 4.6, tr(r.Notice), "", "L", false)
		pdf.Ln(1)
	}
	pdf.Ln(3)
}

func writeTableHeader(pdf *fpdf.Fpdf, labels []string, widths []float64) {
	pdf.SetFont("Helvetica", "B", pdfHeaderSize)
	height := 1
	lines := make([][]string, len(labels))
	for i, l := range labels {
		lines[i] = wrapPDFText(pdf, l, widths[i]-2*pdfCellPadX)
		height = max(height, len(lines[i]))
	}
	h := float64(height)*pdfHeaderLineH + 2*pdfCellPadY + 0.6
	y := pdf.GetY()
	setFill(pdf, pdfHeadBG)
	pdf.Rect(pdfMargin, y, pdfContentW, h, "F")
	setFill(pdf, pdfAccent)
	pdf.Rect(pdfMargin, y, pdfContentW, 0.6, "F")
	setText(pdf, pdfInk)
	x := pdfMargin
	for i, ls := range lines {
		for k, l := range ls {
			pdf.SetXY(x+pdfCellPadX, y+0.6+pdfCellPadY+float64(k)*pdfHeaderLineH)
			pdf.CellFormat(widths[i]-2*pdfCellPadX, pdfHeaderLineH, l, "", 0, "L", false, 0, "")
		}
		x += widths[i]
	}
	pdf.SetXY(pdfMargin, y+h)
}

// pdfColumnWidths sizes each column to its widest value (capped) and fits
// the total to the page: spare room goes to the columns with the most text,
// and when the content is too wide the columns with the most slack give up
// width first. A column is never narrower than the longest word of its
// label, nor, except for IDs, than the longest word in its values, so words
// and timestamps are not split across lines.
func pdfColumnWidths(pdf *fpdf.Fpdf, cols []pdfColumn, labels []string, rows [][]string) []float64 {
	n := len(labels)
	natural := make([]float64, n)
	minimum := make([]float64, n)
	pad := 2 * pdfCellPadX
	for i, l := range labels {
		pdf.SetFont("Helvetica", "B", pdfHeaderSize)
		longest := 0.0
		for _, word := range strings.Fields(l) {
			longest = max(longest, pdf.GetStringWidth(word))
		}
		minimum[i] = max(longest+pad, pdfMinColW)
		natural[i] = max(pdf.GetStringWidth(l)+pad, minimum[i])
	}
	pdf.SetFont("Helvetica", "", pdfBodySize)
	for _, row := range rows {
		for i, v := range row {
			natural[i] = max(natural[i], min(pdf.GetStringWidth(v)+pad, pdfMaxColW))
			switch cols[i].Kind {
			case pdfID:
			case pdfTime:
				minimum[i] = max(minimum[i], pdf.GetStringWidth(v)+pad)
			default:
				for _, word := range strings.Fields(v) {
					minimum[i] = max(minimum[i], min(pdf.GetStringWidth(word)+pad, pdfMaxWordW))
				}
			}
		}
	}
	for i := range natural {
		natural[i] = max(natural[i], minimum[i])
	}

	sumNat, sumMin := 0.0, 0.0
	for i := range natural {
		sumNat += natural[i]
		sumMin += minimum[i]
	}
	widths := make([]float64, n)
	switch {
	case sumNat <= pdfContentW:
		for i := range natural {
			widths[i] = natural[i] * pdfContentW / sumNat
		}
	case sumMin >= pdfContentW:
		for i := range minimum {
			widths[i] = minimum[i] * pdfContentW / sumMin
		}
	default:
		k := (pdfContentW - sumMin) / (sumNat - sumMin)
		for i := range natural {
			widths[i] = minimum[i] + (natural[i]-minimum[i])*k
		}
	}
	return widths
}

// wrapPDFText breaks s into lines no wider than w at the current font,
// splitting at spaces, then inside a word that is still too wide (an ID or
// a long path), preferring a break after '-', ':', '/' or '.'.
func wrapPDFText(pdf *fpdf.Fpdf, s string, w float64) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return []string{""}
	}
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		candidate := word
		if line != "" {
			candidate = line + " " + word
		}
		if pdf.GetStringWidth(candidate) <= w {
			line = candidate
			continue
		}
		if line != "" {
			lines = append(lines, line)
			line = ""
		}
		for pdf.GetStringWidth(word) > w {
			cut := breakPoint(pdf, word, w)
			lines = append(lines, word[:cut])
			word = word[cut:]
		}
		line = word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// breakPoint returns how many bytes of word fit in w, moved back to just
// after a separator when one is in the second half of that span.
func breakPoint(pdf *fpdf.Fpdf, word string, w float64) int {
	fit := 1
	for fit < len(word) && pdf.GetStringWidth(word[:fit+1]) <= w {
		fit++
	}
	for i := fit; i > fit/2; i-- {
		if strings.ContainsRune("-:/.", rune(word[i-1])) {
			return i
		}
	}
	return fit
}

var pdfAcronyms = map[string]string{
	"ssh": "SSH", "scp": "SCP", "rdp": "RDP", "vnc": "VNC", "k8s": "Kubernetes",
	"id": "ID", "ip": "IP", "mfa": "MFA", "api": "API", "pci": "PCI",
}

func formatPDFValue(kind pdfColumnKind, v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	switch kind {
	case pdfTime:
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t.UTC().Format("2006-01-02 15:04:05")
		}
	case pdfEnum:
		return humanizeCode(v)
	case pdfBool:
		switch v {
		case "true":
			return "Yes"
		case "false":
			return "No"
		}
	}
	return v
}

// humanizeCode turns "access_request" into "Access request" and
// "rdp_session" into "RDP session".
func humanizeCode(v string) string {
	words := strings.FieldsFunc(v, func(r rune) bool { return r == '_' || r == ' ' })
	for i, w := range words {
		if a, ok := pdfAcronyms[strings.ToLower(w)]; ok {
			words[i] = a
			continue
		}
		words[i] = strings.ToLower(w)
	}
	out := strings.Join(words, " ")
	if out == "" {
		return v
	}
	return strings.ToUpper(out[:1]) + out[1:]
}

// pdfFilterMeta turns report filters into labelled facts: from/to become one
// period, as_of a point in time, anything else keeps its own name.
func pdfFilterMeta(filters map[string]string) []pdfMeta {
	var meta []pdfMeta
	from, hasFrom := filters["from"]
	to, hasTo := filters["to"]
	switch {
	case hasFrom && hasTo:
		meta = append(meta, pdfMeta{"Period (UTC)", pdfDay(from) + " to " + pdfDay(to)})
	case hasFrom:
		meta = append(meta, pdfMeta{"From (UTC)", pdfDay(from)})
	case hasTo:
		meta = append(meta, pdfMeta{"Until (UTC)", pdfDay(to)})
	}
	if v, ok := filters["as_of"]; ok {
		meta = append(meta, pdfMeta{"As of (UTC)", pdfDay(v)})
	}
	keys := make([]string, 0, len(filters))
	for k := range filters {
		switch k {
		case "from", "to", "as_of", "user_id":
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		label := humanizeCode(k)
		if k == "q" {
			label = "Search"
		}
		meta = append(meta, pdfMeta{label, filters[k]})
	}
	return meta
}

func pdfDay(v string) string {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return v
	}
	return t.UTC().Format("2 Jan 2006 15:04")
}

// plural writes "1 session" or "3 sessions".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
