package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golighthouse/internal/agentready"
	"golighthouse/internal/lighthouse"
	"golighthouse/internal/quantum"
	"golighthouse/internal/siteaudit"
)

// Write saves summary.json, report.md and report.html into dir.
func Write(dir string, site *Site) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(site, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "summary.json"), append(raw, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte(Markdown(site)), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "fixes.md"), []byte(Fixes(site)), 0o644); err != nil {
		return err
	}
	page, err := HTML(site)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "report.html"), page, 0o644)
}

// Fixes is everything worth fixing, written for a coding agent: failing
// agent-readiness checks, failed Lighthouse audits and suggestions, each
// with the evidence needed to find and fix the cause.
func Fixes(site *Site) string {
	var parts []string
	if site.Agent != nil && !site.Agent.Partial {
		parts = append(parts, strings.TrimRight(site.Agent.FixPrompt(false), "\n"))
	}
	if site.Audit != nil {
		parts = append(parts, strings.TrimRight(site.Audit.FixPrompt(true), "\n"))
	}
	if site.Quantum != nil {
		parts = append(parts, strings.TrimRight(site.Quantum.FixPrompt(), "\n"))
	}
	if site.Lighthouse != nil {
		preset := ""
		if site.Lighthouse.Summary != nil {
			preset = site.Lighthouse.Summary.Preset
		}
		parts = append(parts, strings.TrimRight(lighthouse.FixPrompt(site.URL, site.Lighthouse.Pages, preset), "\n"))
	}
	return strings.Join(parts, "\n\n") + "\n"
}

func statusWord(st agentready.Status) string {
	switch st {
	case agentready.Pass:
		return "pass"
	case agentready.Fail:
		return "FAIL"
	case agentready.Unable:
		return "not checked"
	}
	return "info"
}

func mdCell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ")
}

// Markdown renders the whole report as Markdown.
func Markdown(site *Site) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# golighthouse report: %s\n\n", site.URL)
	fmt.Fprintf(&b, "Generated %s by golighthouse %s.\n\n", site.GeneratedAt, site.Version)
	if len(site.Failures) > 0 {
		b.WriteString("**Result: failed**\n\n")
		for _, f := range site.Failures {
			fmt.Fprintf(&b, "- %s\n", f)
		}
		b.WriteString("\n")
	}
	if d := site.Discovery; d != nil {
		fmt.Fprintf(&b, "## Pages\n\n%d pages (source: %s).", len(d.Pages), d.Source)
		for _, n := range d.Notes {
			b.WriteString(" " + n)
		}
		b.WriteString("\n\n")
	}
	if rep := site.Agent; rep != nil {
		fmt.Fprintf(&b, "## Agent readiness\n\n**Score %d/100. Level %d of 5: %s.**\n\n", rep.Score, rep.Level, rep.LevelName)
		if rep.NextLevel != nil {
			fmt.Fprintf(&b, "Next level (%d, %s): %s\n\n", rep.NextLevel.Level, rep.NextLevel.Name, strings.Join(rep.NextLevel.Requirements, "; "))
		}
		b.WriteString("| Category | Passed | Score |\n|---|---|---|\n")
		for _, cs := range rep.Categories {
			score := "not scored"
			if cs.Score != nil {
				score = fmt.Sprintf("%d", *cs.Score)
			}
			name := cs.Title
			if cs.Optional {
				name += " (optional)"
			}
			fmt.Fprintf(&b, "| %s | %d/%d | %s |\n", name, cs.Passed, cs.Total, score)
		}
		b.WriteString("\n| Check | Category | Result | Detail |\n|---|---|---|---|\n")
		for _, res := range rep.Ordered() {
			name := res.Name
			if !res.Scored {
				name += " (optional)"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", mdCell(name), agentready.CategoryTitle(res.Category), statusWord(res.Status), mdCell(res.Message))
		}
		if failing := rep.Failing(false); len(failing) > 0 {
			b.WriteString("\n### Fixes\n\n")
			for _, res := range failing {
				fmt.Fprintf(&b, "- **%s**: %s ([reference](%s))\n", res.Name, res.Fix, res.Spec)
			}
		}
		if ps := rep.Pages; ps != nil {
			fmt.Fprintf(&b, "\n### Per-page agent checks\n\n")
			fmt.Fprintf(&b, "- Markdown negotiation: %d of %d pages\n", ps.Markdown, ps.Reachable)
			fmt.Fprintf(&b, "- Markdown alternate link: %d of %d pages\n", ps.MarkdownAlt, ps.Reachable)
			fmt.Fprintf(&b, "- Agent-useful Link headers: %d of %d pages\n", ps.LinkHeaders, ps.Reachable)
			if ps.WebMCPChecked > 0 {
				fmt.Fprintf(&b, "- WebMCP tools: %d of %d pages\n", ps.WebMCP, ps.WebMCPChecked)
			}
			var bad []string
			for _, r := range ps.Results {
				if r.Error != "" {
					bad = append(bad, fmt.Sprintf("- `%s`: %s", PathOf(r.URL), r.Error))
				} else if !r.Markdown {
					bad = append(bad, fmt.Sprintf("- `%s`: no Markdown version", PathOf(r.URL)))
				}
			}
			if len(bad) > 0 {
				b.WriteString("\nPages to look at:\n\n" + strings.Join(bad, "\n") + "\n")
			}
		}
		b.WriteString("\n")
	}
	if au := site.Audit; au != nil {
		fmt.Fprintf(&b, "## Site audit\n\nHealth %d/100. %d pages audited: %d errors, %d warnings, %d notices.\n\n", au.Health, au.Pages, au.Errors, au.Warnings, au.Notices)
		if len(au.Issues) > 0 {
			b.WriteString("| Severity | Issue | Found | Pages | Examples |\n|---|---|---|---|---|\n")
			for _, is := range au.Issues {
				var ex []string
				for i, f := range is.Items {
					if i == 3 {
						break
					}
					ex = append(ex, "`"+mdCell(truncate(findingLine(f), 120))+"`")
				}
				fmt.Fprintf(&b, "| %s | %s (`%s`) | %d | %d | %s |\n", is.Severity, mdCell(is.Title), is.ID, is.Count, is.Pages, strings.Join(ex, "<br>"))
			}
			b.WriteString("\n")
		}
		if len(au.NotChecked) > 0 {
			b.WriteString("Not checked:\n\n")
			for _, s := range au.NotChecked {
				fmt.Fprintf(&b, "- %s: %s\n", s.Title, s.Reason)
			}
			b.WriteString("\n")
		}
	}
	if site.Quantum != nil {
		quantumMarkdown(&b, site.Quantum)
	}
	if ls := site.Lighthouse; ls != nil {
		s := ls.Summary
		fmt.Fprintf(&b, "## Lighthouse\n\n%d pages audited (%s), %d could not be audited.\n\n", s.Audited, s.Preset, s.Failed)
		if note := adjustmentNote(ls.Pages); note != "" {
			fmt.Fprintf(&b, "%s\n\n", note)
		}
		b.WriteString("| Category | Average | Median | Min | Max |\n|---|---|---|---|---|\n")
		var cats []string
		for _, c := range s.Categories {
			cats = append(cats, c.Category)
			fmt.Fprintf(&b, "| %s | %d | %d | %d | %d |\n", c.Category, c.Average, c.Median, c.Min, c.Max)
		}
		for _, group := range []struct {
			title string
			list  []lighthouse.CommonAudit
		}{
			{"Most common failed audits\n\nThese lower the category score.", s.Common},
			{"Most common suggestions\n\nLighthouse insights that do not affect any score.", s.Suggested},
		} {
			if len(group.list) == 0 {
				continue
			}
			b.WriteString("\n### " + group.title + "\n\n| Pages | Category | Audit | Example |\n|---|---|---|---|\n")
			for _, c := range group.list {
				fmt.Fprintf(&b, "| %d | %s | %s (`%s`) | `%s` |\n", c.Pages, c.Category, mdCell(c.Title), c.ID, PathOf(c.Examples[0]))
			}
		}
		b.WriteString("\n### Pages\n\n| Page |")
		for _, c := range cats {
			b.WriteString(" " + lighthouse.CategoryShort[c] + " |")
		}
		b.WriteString(" LCP | TBT | CLS |\n|---|" + strings.Repeat("---|", len(cats)+3) + "\n")
		rows := append([]lighthouse.Page{}, ls.Pages...)
		sort.SliceStable(rows, func(i, j int) bool { return worst(rows[i]) < worst(rows[j]) })
		for _, pg := range rows {
			if pg.Error != "" {
				fmt.Fprintf(&b, "| `%s` | error: %s |%s\n", PathOf(pg.URL), mdCell(pg.Error), strings.Repeat(" |", len(cats)+2))
				continue
			}
			fmt.Fprintf(&b, "| `%s` |", PathOf(pg.URL))
			for _, c := range cats {
				if v, ok := pg.Scores[c]; ok {
					fmt.Fprintf(&b, " %d |", v)
				} else {
					b.WriteString(" - |")
				}
			}
			fmt.Fprintf(&b, " %s | %s | %s |\n", pg.Metrics["lcp"].Display, pg.Metrics["tbt"].Display, pg.Metrics["cls"].Display)
		}
	}
	return b.String()
}

type htmlCheck struct {
	*agentready.Result
	CategoryTitle string
}

type htmlPage struct {
	lighthouse.Page
	Path   string
	Cells  []htmlScore
	Report string
}

type htmlScore struct {
	Has   bool
	Value int
}

type htmlData struct {
	*Site
	Checks     []htmlCheck
	Cats       []string
	CatShort   []string
	Pages      []htmlPage
	PageChecks []agentready.PageResult

	// What the report leads with.
	Verdict    string
	Priorities []htmlPriority
	MoreToFix  int
	// AgentFailed counts failed checks that lower the score.
	AgentFailed                     int
	PriorityTotal                   int
	Headline                        string
	AuditState, AgentState, LHState htmlState

	// The quantum-readiness section.
	QuantumState                                        htmlState
	QuantumFailed, QuantumWarn, QuantumOK, QuantumOther []quantum.Check
	// QuantumScoredFailed counts failed checks that lower the score.
	QuantumScoredFailed int

	ChecksFailed, ChecksOther, ChecksPassed  []htmlCheck
	AuditErrors, AuditWarnings, AuditNotices []siteaudit.Issue
	PagesAttention, PagesFine                []htmlPage
}

// htmlState is the one-line reading of a section: its colour, a short
// label for the corner, and a headline with a sentence under it.
type htmlState struct {
	Class, Icon, Label, Headline, Sub string
}

func rating(score int) string {
	switch {
	case score >= 90:
		return "Excellent"
	case score >= 75:
		return "Good"
	case score >= 50:
		return "Needs work"
	}
	return "Poor"
}

func stateIcon(class string) string {
	switch class {
	case "good":
		return "ok"
	case "mid":
		return "warn"
	}
	return "error"
}

// ring draws a score from 0 to 100 as a circle that fills.
func ring(score, size int) template.HTML {
	score = max(0, min(100, score))
	const circumference = 263.9 // 2 * pi * 42
	return template.HTML(fmt.Sprintf(`<svg class="ring %s" width="%d" height="%d" viewBox="0 0 100 100" role="img" aria-label="%d out of 100"><circle class="in" cx="50" cy="50" r="42"/><circle class="tr" cx="50" cy="50" r="42" fill="none" stroke-width="8"/><circle class="va" cx="50" cy="50" r="42" fill="none" stroke-width="8" stroke-linecap="round" stroke-dasharray="%.1f %.1f" transform="rotate(-90 50 50)"/><text x="50" y="%d" text-anchor="middle" font-size="30">%d</text>%s</svg>`,
		scoreClass(score), size, size, score, circumference*float64(score)/100, circumference,
		map[bool]int{true: 55, false: 61}[size >= 120], score,
		map[bool]string{true: `<text class="of" x="50" y="70" text-anchor="middle" font-size="10">out of 100</text>`, false: ""}[size >= 120]))
}

// states writes the reading of each section.
func (d *htmlData) states() {
	if a := d.Audit; a != nil {
		st := htmlState{Class: scoreClass(a.Health), Headline: rating(a.Health) + " site health"}
		kinds := len(d.AuditErrors)
		switch {
		case kinds > 0:
			st.Class = map[bool]string{true: "bad", false: st.Class}[st.Class == "good"]
			st.Label = plural(kinds, "kind of error", "kinds of error")
			st.Sub = plural(kinds, "kind of error needs", "kinds of error need") + " fixing, on " + plural(a.PagesWithErrors, "page", "pages") + "."
		case len(d.AuditWarnings) > 0:
			st.Label = "No errors"
			st.Sub = "Nothing is broken. " + plural(len(d.AuditWarnings), "kind of warning is", "kinds of warning are") + " worth a look."
		default:
			st.Label, st.Sub = "No issues", "No errors or warnings were found."
		}
		st.Icon = stateIcon(st.Class)
		d.AuditState = st
	}
	if a := d.Agent; a != nil {
		st := htmlState{Class: scoreClass(a.Score), Headline: rating(a.Score) + " agent readiness"}
		switch n := len(d.ChecksFailed); {
		case n == 0:
			st.Sub = "Every check passed."
		case n == 1:
			st.Sub = "One issue requires attention."
		default:
			st.Sub = fmt.Sprintf("%d issues require attention.", n)
		}
		st.Icon = stateIcon(st.Class)
		d.AgentState = st
	}
	if q := d.Quantum; q != nil {
		st := htmlState{Class: quantumLevelClass(q.Level), Label: q.Headline}
		switch {
		case !q.Reachable:
			st.Headline, st.Label = "Could not be scanned", "Not scanned"
		case q.Level == quantum.LevelReady:
			st.Headline = "Ready for post-quantum key exchange"
		case q.Level == quantum.LevelPartial:
			st.Headline = "Nearly quantum-ready"
		default:
			st.Headline = "Not quantum-ready yet"
		}
		st.Sub = q.Summary
		st.Icon = stateIcon(st.Class)
		d.QuantumState = st
	}
	if ls := d.Lighthouse; ls != nil {
		st := htmlState{Class: "good", Label: "All pages healthy"}
		if n := len(d.PagesAttention); n > 0 {
			st.Class, st.Label = "bad", plural(n, "page needs attention", "pages need attention")
			if n*2 < ls.Summary.Audited {
				st.Class = "mid"
			}
		}
		st.Icon = stateIcon(st.Class)
		d.LHState = st
	}
}

// htmlPriority is one line of the "fix first" list.
type htmlPriority struct {
	Area   string // which part of the report it comes from
	Title  string
	Detail string
	Href   string
}

const maxPriorities = 8

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// summarise fills in the verdict and the list of what to fix first:
// site audit errors, failed agent checks that count toward the score,
// then the Lighthouse audits that fail on the most pages.
func (d *htmlData) summarise() {
	var all []htmlPriority
	for _, is := range d.AuditErrors {
		detail := plural(is.Count, "finding", "findings")
		if is.Pages > 0 {
			detail += " on " + plural(is.Pages, "page", "pages")
		}
		all = append(all, htmlPriority{Area: "Site audit", Title: is.Title, Detail: detail, Href: "#issue-" + is.ID})
	}
	for _, c := range d.ChecksFailed {
		if c.Scored && !c.Optional {
			all = append(all, htmlPriority{Area: "Agent readiness", Title: c.Name, Detail: c.Message, Href: "#check-" + c.ID})
		}
	}
	for _, c := range d.QuantumFailed {
		if c.Scored() {
			all = append(all, htmlPriority{Area: "Quantum readiness", Title: c.Title, Detail: c.Summary, Href: "#qcheck-" + c.ID})
		}
	}
	if q := d.Quantum; q != nil && !q.Reachable {
		all = append(all, htmlPriority{Area: "Quantum readiness", Title: "The TLS endpoint could not be scanned", Detail: q.Error, Href: "#quantum"})
	}
	if ls := d.Lighthouse; ls != nil {
		for _, c := range ls.Summary.Common {
			all = append(all, htmlPriority{Area: "Lighthouse", Title: c.Title, Detail: "fails on " + plural(c.Pages, "page", "pages"), Href: "#lh-failed"})
		}
	}
	d.PriorityTotal = len(all)
	d.Priorities = all
	if len(all) > maxPriorities {
		d.Priorities, d.MoreToFix = all[:maxPriorities], len(all)-maxPriorities
	}
	var parts []string
	if d.Audit != nil && d.Audit.Errors > 0 {
		parts = append(parts, plural(d.Audit.Errors, "site audit error", "site audit errors"))
	}
	for _, c := range d.ChecksFailed {
		if c.Scored && !c.Optional {
			d.AgentFailed++
		}
	}
	if d.AgentFailed > 0 {
		parts = append(parts, plural(d.AgentFailed, "failed agent check", "failed agent checks"))
	}
	for _, c := range d.QuantumFailed {
		if c.Scored() {
			d.QuantumScoredFailed++
		}
	}
	if d.QuantumScoredFailed > 0 {
		parts = append(parts, plural(d.QuantumScoredFailed, "failed quantum-readiness check", "failed quantum-readiness checks"))
	}
	if d.Quantum != nil && !d.Quantum.Reachable {
		parts = append(parts, "the TLS endpoint could not be scanned for quantum readiness")
	}
	if n := len(d.PagesAttention); n > 0 {
		parts = append(parts, plural(n, "page", "pages")+" below 90 in Lighthouse")
	}
	d.states()
	switch {
	case len(all) == 0:
		d.Headline = "Your website is in good shape"
	case len(all) == 1:
		d.Headline = "One problem needs your attention"
	default:
		d.Headline = fmt.Sprintf("%d problems need your attention", len(all))
	}
	switch {
	case len(parts) > 0:
		d.Verdict = strings.Join(parts, ", ") + "."
	case d.Audit != nil && d.Audit.Warnings > 0:
		d.Verdict = "Nothing is failing. " + plural(d.Audit.Warnings, "warning", "warnings") + " to look at."
	default:
		d.Verdict = "Nothing is failing."
	}
}

func scoreClass(v int) string {
	switch {
	case v >= 90:
		return "good"
	case v >= 50:
		return "mid"
	}
	return "bad"
}

var htmlTmpl = template.Must(template.New("report").Funcs(template.FuncMap{
	"scoreClass": scoreClass,
	"sevClass": func(s siteaudit.Severity) string {
		switch s {
		case siteaudit.Error:
			return "bad"
		case siteaudit.Warning:
			return "mid"
		}
		return ""
	},
	"path":  PathOf,
	"deref": func(p *int) int { return *p },
	"join":  strings.Join,
	"sub":   func(a, b int) int { return a - b },
	"issuesArg": func(issues []siteaudit.Issue, total int, class, pill string) map[string]any {
		return map[string]any{"Issues": issues, "Total": total, "Class": class, "Pill": pill}
	},
	"checksArg": func(checks []htmlCheck, class string) map[string]any {
		return map[string]any{"Checks": checks, "Class": class}
	},
	"qchecksArg": func(checks []quantum.Check, class string) map[string]any {
		return map[string]any{"Checks": checks, "Class": class}
	},
	"qLevelClass": quantumLevelClass,
	"yesNo":       yesNo,
	"quickGroup":  quickGroup,
	"auditsArg": func(audits []lighthouse.CommonAudit, total int, class, pill string) map[string]any {
		return map[string]any{"Audits": audits, "Total": total, "Class": class, "Pill": pill}
	},
	"head":           func(a []lighthouse.CommonAudit, n int) []lighthouse.CommonAudit { return a[:min(n, len(a))] },
	"tail":           func(a []lighthouse.CommonAudit, n int) []lighthouse.CommonAudit { return a[min(n, len(a)):] },
	"ring":           ring,
	"adjustmentNote": adjustmentNote,
	"rating":         rating,
	"plural":         plural,
	"when": func(stamp string) string {
		t, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			return stamp
		}
		return t.Format("2 January 2006, 15:04 MST")
	},
	"issueTitle": func(id string) string {
		if d := siteaudit.Find(id); d != nil {
			return d.Title
		}
		return id
	},
	"checkAbout": func(id string) string {
		if c := agentready.FindCheck(id); c != nil {
			return c.Summary
		}
		return ""
	},
	"levels": func() []int { return []int{1, 2, 3, 4, 5} },
	"pct": func(part, whole int) int {
		if whole <= 0 || part <= 0 {
			return 0
		}
		return min(100, max(2, part*100/whole))
	},
	"pagesArg": func(cats []string, pages []htmlPage) map[string]any {
		return map[string]any{"Cats": cats, "Pages": pages}
	},
	"label": func(v any) string {
		name := fmt.Sprint(v)
		if l, ok := map[string]string{"mobile": "Mobile", "desktop": "Desktop", "performance": "Performance", "accessibility": "Accessibility", "best-practices": "Best practices", "seo": "SEO"}[name]; ok {
			return l
		}
		return name
	},
}).Parse(htmlSource))

// HTML renders the whole report as one self-contained page.
func HTML(site *Site) ([]byte, error) {
	data := htmlData{Site: site}
	if site.Agent != nil {
		for _, res := range site.Agent.Ordered() {
			c := htmlCheck{Result: res, CategoryTitle: agentready.CategoryTitle(res.Category)}
			data.Checks = append(data.Checks, c)
			switch res.Status {
			case agentready.Fail:
				data.ChecksFailed = append(data.ChecksFailed, c)
			case agentready.Pass:
				data.ChecksPassed = append(data.ChecksPassed, c)
			default:
				data.ChecksOther = append(data.ChecksOther, c)
			}
		}
		// Failures that count toward the score come first.
		sort.SliceStable(data.ChecksFailed, func(i, j int) bool { return data.ChecksFailed[i].Scored && !data.ChecksFailed[j].Scored })
		if site.Agent.Pages != nil {
			data.PageChecks = site.Agent.Pages.Results
		}
	}
	if site.Audit != nil {
		for _, is := range site.Audit.Issues {
			switch is.Severity {
			case siteaudit.Error:
				data.AuditErrors = append(data.AuditErrors, is)
			case siteaudit.Warning:
				data.AuditWarnings = append(data.AuditWarnings, is)
			default:
				data.AuditNotices = append(data.AuditNotices, is)
			}
		}
	}
	if q := site.Quantum; q != nil {
		for _, c := range q.Checks {
			switch c.Status {
			case quantum.Fail:
				data.QuantumFailed = append(data.QuantumFailed, c)
			case quantum.Warn:
				data.QuantumWarn = append(data.QuantumWarn, c)
			case quantum.Pass:
				data.QuantumOK = append(data.QuantumOK, c)
			default:
				data.QuantumOther = append(data.QuantumOther, c)
			}
		}
		// Failures that count toward the score come first.
		sort.SliceStable(data.QuantumFailed, func(i, j int) bool { return data.QuantumFailed[i].Scored() && !data.QuantumFailed[j].Scored() })
	}
	if ls := site.Lighthouse; ls != nil {
		for _, c := range ls.Summary.Categories {
			data.Cats = append(data.Cats, c.Category)
			data.CatShort = append(data.CatShort, lighthouse.CategoryShort[c.Category])
		}
		rows := append([]lighthouse.Page{}, ls.Pages...)
		sort.SliceStable(rows, func(i, j int) bool { return worst(rows[i]) < worst(rows[j]) })
		for _, pg := range rows {
			hp := htmlPage{Page: pg, Path: PathOf(pg.URL)}
			for _, c := range data.Cats {
				v, ok := pg.Scores[c]
				hp.Cells = append(hp.Cells, htmlScore{Has: ok, Value: v})
			}
			if pg.HTMLReport != "" && site.OutputDir != "" {
				if rel, err := filepath.Rel(site.OutputDir, pg.HTMLReport); err == nil {
					hp.Report = filepath.ToSlash(rel)
				}
			}
			data.Pages = append(data.Pages, hp)
			attention := pg.Error != ""
			for _, cell := range hp.Cells {
				if cell.Has && cell.Value < 90 {
					attention = true
				}
			}
			if attention {
				data.PagesAttention = append(data.PagesAttention, hp)
			} else {
				data.PagesFine = append(data.PagesFine, hp)
			}
		}
	}
	data.summarise()
	var buf bytes.Buffer
	if err := htmlTmpl.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
