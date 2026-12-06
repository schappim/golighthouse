// Package report renders scan results for terminals, Markdown and HTML.
package report

import (
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"

	"golighthouse/internal/agentready"
	"golighthouse/internal/crawl"
	"golighthouse/internal/lighthouse"
	"golighthouse/internal/quantum"
	"golighthouse/internal/siteaudit"
	"golighthouse/internal/toolchain"
)

// LighthouseSection is the Lighthouse half of a site report.
type LighthouseSection struct {
	Summary    *lighthouse.Summary    `json:"summary"`
	Violations []lighthouse.Violation `json:"violations"`
	Pages      []lighthouse.Page      `json:"pages"`
}

// Site is everything one run produced.
type Site struct {
	Tool        string             `json:"tool"`
	Version     string             `json:"version"`
	URL         string             `json:"url"`
	GeneratedAt string             `json:"generatedAt"`
	OutputDir   string             `json:"outputDir,omitempty"`
	Discovery   *crawl.Result      `json:"discovery,omitempty"`
	Agent       *agentready.Report `json:"agent,omitempty"`
	Audit       *siteaudit.Report  `json:"audit,omitempty"`
	Quantum     *quantum.Report    `json:"quantum,omitempty"`
	Lighthouse  *LighthouseSection `json:"lighthouse,omitempty"`
	Toolchain   *toolchain.Tools   `json:"toolchain,omitempty"`
	Passed      bool               `json:"passed"`
	Failures    []string           `json:"failures"`
}

// Painter colours terminal text; with Color off it returns text unchanged.
type Painter struct{ Color bool }

func (p Painter) wrap(code, s string) string {
	if !p.Color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}
func (p Painter) Green(s string) string  { return p.wrap("32", s) }
func (p Painter) Red(s string) string    { return p.wrap("31", s) }
func (p Painter) Yellow(s string) string { return p.wrap("33", s) }
func (p Painter) Dim(s string) string    { return p.wrap("2", s) }
func (p Painter) Bold(s string) string   { return p.wrap("1", s) }

// Score colours a 0-100 score the way Lighthouse does.
func (p Painter) Score(v int) string {
	s := fmt.Sprintf("%3d", v)
	switch {
	case v >= 90:
		return p.Green(s)
	case v >= 50:
		return p.Yellow(s)
	}
	return p.Red(s)
}

// StatusMark is the symbol and word for a check status.
func (p Painter) StatusMark(st agentready.Status) string {
	switch st {
	case agentready.Pass:
		return p.Green("✓ pass")
	case agentready.Fail:
		return p.Red("✗ fail")
	case agentready.Unable:
		return p.Yellow("? n/a ")
	}
	return p.Dim("- info")
}

// PathOf shortens a URL to its path for tables.
func PathOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	p := u.Path
	if p == "" {
		p = "/"
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	return p
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n || n < 2 {
		return s
	}
	return string(r[:n-1]) + "…"
}

// AgentText prints an agent-readiness report.
func AgentText(w io.Writer, rep *agentready.Report, p Painter, verbose bool) {
	fmt.Fprintf(w, "%s  %s\n", p.Bold("Agent readiness"), rep.URL)
	if rep.Partial {
		fmt.Fprintf(w, "%s\n", p.Dim("Only some checks were run, so there is no overall score or level."))
	} else {
		fmt.Fprintf(w, "Score %s/100   Level %d of 5: %s\n", p.Bold(strings.TrimSpace(p.Score(rep.Score))), rep.Level, p.Bold(rep.LevelName))
	}
	if rep.NextLevel != nil && !rep.Partial {
		fmt.Fprintf(w, "%s\n", p.Dim(fmt.Sprintf("Next: level %d (%s): %s", rep.NextLevel.Level, rep.NextLevel.Name, strings.Join(rep.NextLevel.Requirements, "; "))))
	}
	for _, cs := range rep.Categories {
		var rows []*agentready.Result
		for _, res := range rep.Ordered() {
			if res.Category == cs.ID {
				rows = append(rows, res)
			}
		}
		if len(rows) == 0 {
			continue
		}
		head := cs.Title
		switch {
		case cs.Score != nil:
			head += fmt.Sprintf("  %d/%d  %s", cs.Passed, cs.Total, strings.TrimSpace(p.Score(*cs.Score)))
		default:
			head += "  " + p.Dim("not scored")
		}
		if cs.Optional {
			head += p.Dim("  (does not affect the score)")
		}
		fmt.Fprintf(w, "\n%s\n", p.Bold(head))
		for _, res := range rows {
			tag := ""
			if !res.Scored {
				tag = p.Dim(" (optional)")
			}
			fmt.Fprintf(w, "  %s  %-32s %s%s\n", p.StatusMark(res.Status), truncate(res.Name, 32), res.Message, tag)
			if verbose {
				for _, ev := range res.Evidence {
					if ev.Action == "conclude" {
						continue
					}
					mark := p.Dim("·")
					switch ev.Finding.Outcome {
					case "positive":
						mark = p.Green("+")
					case "negative":
						mark = p.Red("-")
					}
					fmt.Fprintf(w, "            %s %s: %s\n", mark, ev.Label, ev.Finding.Summary)
				}
			}
			if res.Status == agentready.Fail && res.Fix != "" && (verbose || res.Scored) {
				fmt.Fprintf(w, "            %s %s\n", p.Yellow("fix:"), res.Fix)
			}
		}
	}
	if len(rep.CommerceSignals) > 0 || rep.IsCommerce {
		fmt.Fprintf(w, "\n%s\n", p.Dim(fmt.Sprintf("Commerce site: %v (signals: %s)", rep.IsCommerce, strings.Join(rep.CommerceSignals, ", "))))
	}
	if rep.Pages != nil {
		PagesText(w, rep.Pages, p)
	}
}

// PagesText prints the per-page agent checks.
func PagesText(w io.Writer, ps *agentready.PageSummary, p Painter) {
	fmt.Fprintf(w, "\n%s\n", p.Bold(fmt.Sprintf("Per-page agent checks (%d pages)", ps.Pages)))
	fmt.Fprintf(w, "  Markdown negotiation   %d/%d pages\n", ps.Markdown, ps.Reachable)
	fmt.Fprintf(w, "  Markdown alternate     %d/%d pages link a text/markdown version\n", ps.MarkdownAlt, ps.Reachable)
	fmt.Fprintf(w, "  Agent Link headers     %d/%d pages\n", ps.LinkHeaders, ps.Reachable)
	if ps.WebMCPChecked > 0 {
		fmt.Fprintf(w, "  WebMCP tools           %d/%d pages\n", ps.WebMCP, ps.WebMCPChecked)
	}
	shown := 0
	for _, r := range ps.Results {
		if r.Error != "" {
			if shown < 15 {
				fmt.Fprintf(w, "  %s %s  %s\n", p.Red("✗"), PathOf(r.URL), r.Error)
			}
			shown++
		}
	}
	missing := 0
	for _, r := range ps.Results {
		if r.Error == "" && !r.Markdown {
			if missing < 15 {
				fmt.Fprintf(w, "  %s no Markdown: %s\n", p.Yellow("!"), PathOf(r.URL))
			}
			missing++
		}
	}
	if shown > 15 || missing > 15 {
		fmt.Fprintf(w, "  %s\n", p.Dim("... more in the report files"))
	}
}

// LighthouseText prints a Lighthouse section.
func LighthouseText(w io.Writer, ls *LighthouseSection, p Painter, maxRows int) {
	s := ls.Summary
	fmt.Fprintf(w, "%s  %s audited", p.Bold("Lighthouse"), pages(s.Audited))
	if s.Failed > 0 {
		fmt.Fprintf(w, ", %s", p.Red(fmt.Sprintf("%d could not be audited", s.Failed)))
	}
	fmt.Fprintf(w, "  %s\n", p.Dim("("+s.Preset+")"))
	if len(s.Categories) > 0 {
		fmt.Fprintf(w, "\n  %-16s %4s %6s %4s %4s\n", "Category", "Avg", "Median", "Min", "Max")
		for _, c := range s.Categories {
			fmt.Fprintf(w, "  %-16s  %s    %s  %s  %s\n", c.Category, p.Score(c.Average), p.Score(c.Median), p.Score(c.Min), p.Score(c.Max))
		}
	}
	cats := make([]string, 0, len(s.Categories))
	for _, c := range s.Categories {
		cats = append(cats, c.Category)
	}
	if len(ls.Pages) > 0 {
		fmt.Fprintf(w, "\n ")
		for _, c := range cats {
			fmt.Fprintf(w, " %4s", lighthouse.CategoryShort[c])
		}
		fmt.Fprintf(w, "   %-7s %-7s %-6s  %s\n", "LCP", "TBT", "CLS", "Page")
		rows := append([]lighthouse.Page{}, ls.Pages...)
		// Worst pages first: that is where the work is.
		sort.SliceStable(rows, func(i, j int) bool { return worst(rows[i]) < worst(rows[j]) })
		for i, pg := range rows {
			if maxRows > 0 && i >= maxRows {
				fmt.Fprintf(w, "  %s\n", p.Dim(fmt.Sprintf("... %d more pages in the report files", len(rows)-maxRows)))
				break
			}
			if pg.Error != "" {
				fmt.Fprintf(w, "  %s %s  %s\n", p.Red("✗"), PathOf(pg.URL), p.Red(pg.Error))
				continue
			}
			fmt.Fprint(w, " ")
			for _, c := range cats {
				if v, ok := pg.Scores[c]; ok {
					fmt.Fprintf(w, "  %s", p.Score(v))
				} else {
					fmt.Fprintf(w, "    -")
				}
			}
			fmt.Fprintf(w, "   %-7s %-7s %-6s  %s\n", pg.Metrics["lcp"].Display, pg.Metrics["tbt"].Display, pg.Metrics["cls"].Display, PathOf(pg.URL))
		}
	}
	if note := adjustmentNote(ls.Pages); note != "" {
		fmt.Fprintf(w, "\n  %s\n", p.Dim(note))
	}
	commonAudits(w, &p, "Most common failed audits (these lower the score)", s.Common, 12)
	commonAudits(w, &p, "Most common suggestions (no effect on the score)", s.Suggested, 8)
	if len(ls.Violations) > 0 {
		fmt.Fprintf(w, "\n  %s\n", p.Red(fmt.Sprintf("%d page scores are below the --min-score thresholds", len(ls.Violations))))
		for i, v := range ls.Violations {
			if i >= 15 {
				break
			}
			fmt.Fprintf(w, "  %s %s %d < %d  %s\n", p.Red("✗"), v.Category, v.Score, v.Min, PathOf(v.URL))
		}
	}
}

// AuditText prints the site audit: health, then each issue with a few of
// the places it occurs.
func AuditText(w io.Writer, rep *siteaudit.Report, p Painter, perIssue int) {
	fmt.Fprintf(w, "%s  %s\n", p.Bold("Site audit"), rep.URL)
	fmt.Fprintf(w, "Health %s/100   %s audited   %s, %s, %s\n", p.Bold(strings.TrimSpace(p.Score(rep.Health))), pages(rep.Pages),
		p.Red(fmt.Sprintf("%d errors", rep.Errors)), p.Yellow(fmt.Sprintf("%d warnings", rep.Warnings)), fmt.Sprintf("%d notices", rep.Notices))
	if rep.Sampled {
		fmt.Fprintf(w, "%s\n", p.Dim("Only part of the site was audited, so click depth and orphaned pages were not checked."))
	}
	for _, n := range rep.Notes {
		fmt.Fprintf(w, "%s\n", p.Dim(n))
	}
	titles := map[siteaudit.Severity]string{siteaudit.Error: "Errors", siteaudit.Warning: "Warnings", siteaudit.Notice: "Notices (no effect on health)"}
	for _, sev := range []siteaudit.Severity{siteaudit.Error, siteaudit.Warning, siteaudit.Notice} {
		first := true
		for _, is := range rep.Issues {
			if is.Severity != sev {
				continue
			}
			if first {
				fmt.Fprintf(w, "\n%s\n", p.Bold(titles[sev]))
				first = false
			}
			count := fmt.Sprintf("%5d", is.Count)
			switch sev {
			case siteaudit.Error:
				count = p.Red(count)
			case siteaudit.Warning:
				count = p.Yellow(count)
			}
			fmt.Fprintf(w, "  %s  %s %s\n", count, is.Title, p.Dim("("+is.ID+")"))
			for i, f := range is.Items {
				if i >= perIssue {
					fmt.Fprintf(w, "           %s\n", p.Dim(fmt.Sprintf("... %d more", is.Count-perIssue)))
					break
				}
				fmt.Fprintf(w, "           %s\n", p.Dim(truncate(findingLine(f), 150)))
			}
		}
	}
	if len(rep.Issues) == 0 {
		fmt.Fprintf(w, "\n%s\n", p.Green("No issues found."))
	}
	fmt.Fprintf(w, "\n%s\n", p.Dim(fmt.Sprintf("%d checks passed, %d not checked (golighthouse checks --audit lists them all). %d links and files checked.",
		len(rep.Passed), len(rep.NotChecked), rep.LinksChecked)))
}

// findingLine is one finding as "page: target (detail)".
func findingLine(f siteaudit.Finding) string {
	s := PathOf(f.URL)
	if f.Target != "" {
		s += " -> " + f.Target
	}
	if f.Detail != "" {
		s += "  (" + f.Detail + ")"
	}
	return s
}

func commonAudits(w io.Writer, p *Painter, title string, list []lighthouse.CommonAudit, limit int) {
	if len(list) == 0 {
		return
	}
	fmt.Fprintf(w, "\n  %s\n", p.Bold(title))
	for i, c := range list {
		if i >= limit {
			fmt.Fprintf(w, "  %s\n", p.Dim(fmt.Sprintf("... %d more in the report files", len(list)-limit)))
			break
		}
		fmt.Fprintf(w, "  %10s  %-14s %s\n", pages(c.Pages), c.Category, c.Title)
	}
}

func pages(n int) string {
	if n == 1 {
		return "1 page"
	}
	return fmt.Sprintf("%d pages", n)
}

// worst is the lowest category score of a page; failed pages sort first.
func worst(pg lighthouse.Page) int {
	if pg.Error != "" {
		return -1
	}
	low := 101
	for _, v := range pg.Scores {
		if v < low {
			low = v
		}
	}
	return low
}

// adjustmentNote explains category scores golighthouse changed from
// Lighthouse's own, or is empty when there are none.
func adjustmentNote(pages []lighthouse.Page) string {
	n := 0
	var example *lighthouse.Adjustment
	for i := range pages {
		if len(pages[i].Adjustments) > 0 {
			n++
			if example == nil {
				example = &pages[i].Adjustments[0]
			}
		}
	}
	if n == 0 {
		return ""
	}
	cat := lighthouse.CategoryShort[example.Category]
	return fmt.Sprintf("%s counts robots.txt as valid on %s: %s. Lighthouse and PageSpeed Insights show %s %d where this report shows %d. --raw-scores reports Lighthouse's own numbers.",
		cat, plural(n, "page", "pages"), example.Reason, cat, example.Lighthouse, example.Score)
}
