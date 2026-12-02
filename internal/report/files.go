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

	"golighthouse/internal/agentready"
	"golighthouse/internal/lighthouse"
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
	if ls := site.Lighthouse; ls != nil {
		s := ls.Summary
		fmt.Fprintf(&b, "## Lighthouse\n\n%d pages audited (%s), %d could not be audited.\n\n", s.Audited, s.Preset, s.Failed)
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

	ChecksFailed, ChecksOther, ChecksPassed  []htmlCheck
	AuditErrors, AuditWarnings, AuditNotices []siteaudit.Issue
	PagesAttention, PagesFine                []htmlPage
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
	if ls := d.Lighthouse; ls != nil {
		for _, c := range ls.Summary.Common {
			all = append(all, htmlPriority{Area: "Lighthouse", Title: c.Title, Detail: "fails on " + plural(c.Pages, "page", "pages"), Href: "#lh-failed"})
		}
	}
	d.Priorities = all
	if len(all) > maxPriorities {
		d.Priorities, d.MoreToFix = all[:maxPriorities], len(all)-maxPriorities
	}
	var parts []string
	if d.Audit != nil && d.Audit.Errors > 0 {
		parts = append(parts, plural(d.Audit.Errors, "site audit error", "site audit errors"))
	}
	failed := 0
	for _, c := range d.ChecksFailed {
		if c.Scored && !c.Optional {
			failed++
		}
	}
	if failed > 0 {
		parts = append(parts, plural(failed, "failed agent check", "failed agent checks"))
	}
	if n := len(d.PagesAttention); n > 0 {
		parts = append(parts, plural(n, "page", "pages")+" below 90 in Lighthouse")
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
	"pagesArg": func(cats []string, pages []htmlPage) map[string]any {
		return map[string]any{"Cats": cats, "Pages": pages}
	},
	"label": func(v any) string {
		name := fmt.Sprint(v)
		if l, ok := map[string]string{"performance": "Performance", "accessibility": "Accessibility", "best-practices": "Best practices", "seo": "SEO"}[name]; ok {
			return l
		}
		return name
	},
}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>golighthouse report: {{.URL}}</title>
<style>
/* Tokens. Light: white cards on a blue-grey ground. Dark: neutral, no navy. */
:root{--bg:#f2f4f7;--card:#fff;--raised:#f6f7f9;--line:#e4e6ea;--rule:#eef0f2;--fg:#0a0a0a;--mut:#5f6368;--hue:#1d5fbf;
--good:#247b50;--mid:#92400e;--bad:#c4242a;--goodbg:#dcfae5;--goodink:#04250e;--midbg:#fff4d6;--midink:#6b3a05;--badbg:#ffedea;--badink:#831c1e;--neutbg:#eceef1;--neutink:#3d4046}
@media (prefers-color-scheme:dark){:root{--bg:#000;--card:#111;--raised:#191919;--line:#2a2a2a;--rule:#1c1c1c;--fg:#fff;--mut:#b4b4b4;--hue:#6ea8ff;
--good:#3fc07a;--mid:#e0a84a;--bad:#e5566f;--goodbg:#172a1d;--goodink:#3fc07a;--midbg:#2e2410;--midink:#e0a84a;--badbg:#2c1a20;--badink:#e5566f;--neutbg:#222;--neutink:#b4b4b4}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);font:14px/20px Inter,-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",sans-serif;-webkit-text-size-adjust:100%}
a{color:inherit;text-underline-offset:2px;text-decoration-color:var(--line)}a:hover{text-decoration-color:currentColor}
a:focus-visible,summary:focus-visible{outline:2px solid var(--hue);outline-offset:2px;border-radius:2px}
.bar{position:sticky;top:0;z-index:2;height:48px;border-bottom:1px solid var(--line);background:var(--card)}
.bar div{max-width:1136px;height:100%;margin:0 auto;padding:0 24px;display:flex;align-items:center;gap:20px;white-space:nowrap;overflow-x:auto}
.bar b{font-weight:600;margin-right:auto;display:flex;align-items:center;gap:8px}
.bar svg{flex:none}.bar a{color:var(--mut);text-decoration:none}.bar a:hover{color:var(--fg)}
main{max-width:1136px;margin:0 auto;padding:32px 24px 80px}
h1{font-size:24px;line-height:32px;font-weight:600;letter-spacing:-.01em;margin:0;overflow-wrap:anywhere}
h2{font-size:16px;line-height:24px;font-weight:600;margin:40px 0 4px}
h3{font-size:14px;font-weight:600;margin:24px 0 8px}
h4{font-size:13px;font-weight:600;margin:14px 0 6px}
p{margin:0 0 12px}p.meta{color:var(--mut);font-size:12px;margin:4px 0 0}.mut{color:var(--mut)}
.lede{margin:12px 0 0;max-width:78ch}
.good{color:var(--good)}.mid{color:var(--mid)}.bad{color:var(--bad)}
/* Headline figures: one card divided by hairlines, label over value. */
.tiles{display:grid;grid-template-columns:repeat(auto-fit,minmax(132px,1fr));gap:1px;margin:20px 0 0;background:var(--line);border:1px solid var(--line);border-radius:8px;overflow:hidden}
.tile{background:var(--card);padding:14px 16px 16px;display:flex;flex-direction:column;gap:6px}
.tile span{color:var(--mut);font-size:12px;line-height:16px}
.tile b{font-size:30px;line-height:32px;font-weight:600;font-variant-numeric:tabular-nums;letter-spacing:-.01em}
.tile b small{font-size:14px;font-weight:400;color:var(--mut);letter-spacing:0}
.tile em{font-style:normal;color:var(--mut);font-size:12px;line-height:16px}
.chip{display:inline-block;min-width:36px;text-align:center;padding:0 7px;border-radius:4px;font-size:12px;line-height:20px;font-weight:500;font-variant-numeric:tabular-nums;white-space:nowrap;background:var(--neutbg);color:var(--neutink);text-transform:capitalize}
.chip.good,.st.pass{background:var(--goodbg);color:var(--goodink)}.chip.mid{background:var(--midbg);color:var(--midink)}
.chip.bad,.st.fail{background:var(--badbg);color:var(--badink)}
.st{display:inline-block;padding:0 7px;border-radius:4px;font-size:12px;line-height:20px;font-weight:500;white-space:nowrap;background:var(--neutbg);color:var(--neutink)}
.wrap{overflow-x:auto;background:var(--card);border:1px solid var(--line);border-radius:8px;margin:8px 0 0}
table{width:100%;border-collapse:collapse}
th,td{text-align:left;padding:10px 16px;border-bottom:1px solid var(--rule);vertical-align:top}
th{font-size:12px;line-height:16px;color:var(--mut);font-weight:400;border-bottom-color:var(--line);white-space:nowrap}
tr:last-child td{border-bottom:0}
td.num,th.num{text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}
code,.id,td.url,a.path,pre.findings{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:13px}
.id{color:var(--mut)}td.url{overflow-wrap:anywhere;line-height:20px}
td.page{width:100%;min-width:300px;overflow-wrap:anywhere}
tr.has-more td{border-bottom:0;padding-bottom:2px}tr.more td{padding-top:0}
.small{font-size:12px;margin-left:8px;white-space:nowrap}
.audit{margin:6px 0 12px;font-size:13px}.audit b{font-weight:600}
pre.findings{margin:6px 0 0;padding:10px 12px;background:var(--raised);border-radius:6px;line-height:18px;color:var(--mut);white-space:pre-wrap;overflow-wrap:anywhere}
details{margin-top:4px}summary{cursor:pointer;color:var(--mut);font-size:13px;width:fit-content}summary:hover{color:var(--fg)}
ul.ev{margin:6px 0 0;padding-left:18px;font-size:13px;color:var(--mut);overflow-wrap:anywhere}ul.ev li.positive{color:var(--good)}ul.ev li.negative{color:var(--bad)}
.fix{margin-top:6px;font-size:13px;color:var(--mut);max-width:72ch}.fix b{font-weight:500;color:var(--fg)}
.fail-box{background:var(--badbg);color:var(--badink);border-radius:8px;padding:12px 16px;margin:16px 0 0}.fail-box b{font-weight:600}.fail-box ul{margin:4px 0 0;padding-left:18px}
/* Spread of a score across the pages: lowest to highest, with the average marked. */
.spread{position:relative;height:20px;min-width:180px}
.spread:before{content:"";position:absolute;left:0;right:0;top:9px;height:2px;background:var(--line)}
.spread i{position:absolute;top:7px;height:6px;min-width:2px;background:var(--hue);border-radius:1px}
.spread u{position:absolute;top:3px;width:2px;height:14px;margin-left:-1px;background:var(--fg)}
.verdict{font-size:16px;line-height:24px;margin:12px 0 0;max-width:78ch}
h2{scroll-margin-top:64px}tr[id],h3[id]{scroll-margin-top:64px}
h2 .count{font-size:13px;font-weight:400;color:var(--mut);margin-left:8px;white-space:nowrap}
h3{display:flex;align-items:center;gap:8px}
.dot{width:8px;height:8px;border-radius:50%;background:var(--mut);flex:none}.dot.bad{background:var(--bad)}.dot.mid{background:var(--mid)}
td.main{width:100%}td.main>b{font-weight:600}tr:target td{background:var(--raised)}
ol.first{list-style:none;margin:8px 0 0;padding:0;background:var(--card);border:1px solid var(--line);border-radius:8px;counter-reset:n}
ol.first li{border-bottom:1px solid var(--rule);counter-increment:n}ol.first li:last-child{border-bottom:0}
ol.first a{display:grid;grid-template-columns:24px minmax(0,5fr) minmax(0,6fr) 120px;gap:12px;padding:10px 16px;text-decoration:none;align-items:baseline}
ol.first a:before{content:counter(n);color:var(--mut);font-variant-numeric:tabular-nums}
ol.first a:hover{background:var(--raised)}ol.first b{font-weight:600}ol.first span{color:var(--mut);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
ol.first em{font-style:normal;font-size:12px;color:var(--mut);text-align:right;white-space:nowrap}
p.after{margin:8px 0 0}
details.fold{margin:12px 0 0}details.fold>summary{font-size:14px;padding:10px 16px;width:auto;background:var(--card);border:1px solid var(--line);border-radius:8px;color:var(--fg)}
details.fold[open]>summary{margin-bottom:8px}details.fold>p,details.fold>ul{margin:8px 16px}
.ids{line-height:22px}
@media (max-width:640px){ol.first a{grid-template-columns:24px 1fr}ol.first span,ol.first em{grid-column:2;text-align:left;white-space:normal}main{padding:24px 16px 64px}.bar div{padding:0 16px}th,td{padding:10px 12px}.tile b{font-size:24px}.tiles{grid-template-columns:1fr 1fr}.tile:last-child:nth-child(odd){grid-column:1/-1}}
</style></head><body>
<nav class="bar"><div><b><svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true"><path fill="currentColor" d="M6 1h4v3H6zM5 5h6l2 10H3z"/></svg>golighthouse</b>{{if .Priorities}}<a href="#first">Fix first</a>{{end}}{{if .Audit}}<a href="#audit">Site audit</a>{{end}}{{if .Agent}}<a href="#agent">Agent readiness</a>{{end}}{{if .Lighthouse}}<a href="#lighthouse">Lighthouse</a>{{end}}<a href="fixes.md">fixes.md</a></div></nav>
<main>
<h1>{{.URL}}</h1>
<p class="meta">Report generated {{.GeneratedAt}} by golighthouse {{.Version}}</p>
<p class="verdict">{{.Verdict}}</p>
{{if .Failures}}<div class="fail-box"><b>Result: failed</b><ul>{{range .Failures}}<li>{{.}}</li>{{end}}</ul></div>{{end}}
<div class="tiles">
{{with .Audit}}<div class="tile"><span>Site health</span><b>{{.Health}}<small> /100</small></b><em>{{if .Errors}}<span class="bad">{{.Errors}} errors</span>{{else}}0 errors{{end}}, {{.Warnings}} warnings</em></div>{{end}}
{{with .Agent}}<div class="tile"><span>Agent readiness</span><b>{{.Score}}<small> /100</small></b><em>Level {{.Level}} of 5: {{.LevelName}}</em></div>{{end}}
{{with .Lighthouse}}{{range .Summary.Categories}}<div class="tile"><span>{{label .Category}}</span><b>{{.Average}}</b><em>average of {{.Pages}} {{if eq .Pages 1}}page{{else}}pages{{end}}</em></div>{{end}}{{end}}
{{with .Discovery}}<div class="tile"><span>Pages found</span><b>{{len .Pages}}</b><em>from {{.Source}}</em></div>{{end}}
</div>

{{if .Priorities}}<h2 id="first">Fix first</h2>
<p class="mut">Errors and failures, most widespread first. The same list, with the evidence and a command to verify each fix, is in <a href="fixes.md">fixes.md</a> for a coding agent.</p>
<ol class="first">{{range .Priorities}}<li><a href="{{.Href}}"><b>{{.Title}}</b><span>{{.Detail}}</span><em>{{.Area}}</em></a></li>{{end}}</ol>
{{if .MoreToFix}}<p class="mut after">and {{.MoreToFix}} more, in the sections below.</p>{{end}}
{{else}}<p class="lede">Warnings and suggestions are below, and in <a href="fixes.md">fixes.md</a> as a task list for a coding agent.</p>{{end}}

{{with .Audit}}<h2 id="audit">Site audit <span class="count">{{.Errors}} errors · {{.Warnings}} warnings · {{.Notices}} notices</span></h2>
<p class="mut">{{.Pages}} pages audited, {{.LinksChecked}} links and files checked. Health {{.Health}}/100: each kind of error on a page costs it 25 points, each kind of warning 5.{{if .Sampled}} Only part of the site was audited, so click depth and orphaned pages were not checked.{{end}}{{range .Notes}} {{.}}{{end}}</p>
{{if not .Issues}}<p>No issues found.</p>{{end}}
{{if $.AuditErrors}}<h3><span class="dot bad"></span>Errors</h3>{{template "issues" $.AuditErrors}}{{end}}
{{if $.AuditWarnings}}<h3><span class="dot mid"></span>Warnings</h3>{{template "issues" $.AuditWarnings}}{{end}}
{{if $.AuditNotices}}<details class="fold"><summary>{{len $.AuditNotices}} {{if eq (len $.AuditNotices) 1}}kind of notice{{else}}kinds of notice{{end}}, for information only</summary>{{template "issues" $.AuditNotices}}</details>{{end}}
<details class="fold"><summary>{{len .Passed}} checks passed{{if .NotChecked}}, {{len .NotChecked}} not checked{{end}}</summary>
{{if .NotChecked}}<ul class="ev">{{range .NotChecked}}<li>{{.Title}}: {{.Reason}}</li>{{end}}</ul>{{end}}
<p class="mut ids">Passed: {{range $i, $id := .Passed}}{{if $i}}, {{end}}<span class="id">{{$id}}</span>{{end}}</p></details>{{end}}

{{with .Agent}}<h2 id="agent">Agent readiness <span class="count">{{len $.ChecksFailed}} failed · {{len $.ChecksPassed}} passed</span></h2>
<p class="mut">Score {{.Score}}/100, level {{.Level}} of 5 ({{.LevelName}}).{{with .NextLevel}} For level {{.Level}} ({{.Name}}): {{join .Requirements "; "}}.{{end}}</p>
<div class="wrap"><table><tr><th>Category</th><th class="num">Passed</th><th class="num">Score</th></tr>
{{range .Categories}}<tr><td>{{.Title}}{{if .Optional}} <span class="mut">(optional, not in the score)</span>{{end}}</td><td class="num">{{.Passed}}/{{.Total}}</td><td class="num">{{if .Score}}<span class="chip {{scoreClass (deref .Score)}}">{{deref .Score}}</span>{{else}}<span class="mut">n/a</span>{{end}}</td></tr>{{end}}
</table></div>
{{if $.ChecksFailed}}<h3><span class="dot bad"></span>Failed checks</h3>{{template "checks" $.ChecksFailed}}{{end}}
{{if $.ChecksOther}}<details class="fold"><summary>{{len $.ChecksOther}} for information or not checked</summary>{{template "checks" $.ChecksOther}}</details>{{end}}
{{if $.ChecksPassed}}<details class="fold"><summary>{{len $.ChecksPassed}} passed</summary>{{template "checks" $.ChecksPassed}}</details>{{end}}
{{with .Pages}}<details class="fold"><summary>Per-page agent checks: Markdown on {{.Markdown}} of {{.Reachable}} pages</summary>
<p class="mut">Markdown negotiation on {{.Markdown}} of {{.Reachable}} pages · Markdown alternate link on {{.MarkdownAlt}} · agent-useful Link headers on {{.LinkHeaders}}{{if .WebMCPChecked}} · WebMCP tools on {{.WebMCP}} of {{.WebMCPChecked}}{{end}}.</p>
<div class="wrap"><table><tr><th>Page</th><th>Markdown</th><th>Alternate</th><th>Link relations</th>{{if .WebMCPChecked}}<th class="num">WebMCP tools</th>{{end}}</tr>
{{range $.PageChecks}}<tr><td class="url"><a href="{{.URL}}">{{path .URL}}</a></td>{{if .Error}}<td colspan="4" class="bad">{{.Error}}</td>{{else}}<td>{{if .Markdown}}<span class="st pass">Yes</span>{{else}}<span class="st fail">No</span>{{end}}</td><td>{{if .MarkdownAlt}}Yes{{else}}<span class="mut">–</span>{{end}}</td><td>{{join .LinkRelations ", "}}</td>{{if .WebMCPTools}}<td class="num">{{deref .WebMCPTools}}</td>{{end}}{{end}}</tr>{{end}}
</table></div></details>{{end}}{{end}}

{{with .Lighthouse}}<h2 id="lighthouse">Lighthouse <span class="count">{{len $.PagesAttention}} of {{.Summary.Audited}} pages need attention</span></h2>
<p class="mut">{{.Summary.Audited}} pages audited ({{.Summary.Preset}}){{if .Summary.Failed}}, {{.Summary.Failed}} could not be audited{{end}}.</p>
<div class="wrap"><table><tr><th>Category</th><th class="num">Average</th><th class="num">Median</th><th class="num">Lowest</th><th class="num">Highest</th><th>Spread across pages, 0 to 100</th></tr>
{{range .Summary.Categories}}<tr><td>{{label .Category}}</td><td class="num"><span class="chip {{scoreClass .Average}}">{{.Average}}</span></td><td class="num">{{.Median}}</td><td class="num">{{.Min}}</td><td class="num">{{.Max}}</td><td><div class="spread" title="Lowest {{.Min}}, average {{.Average}}, highest {{.Max}}"><i style="left:{{.Min}}%;width:{{sub .Max .Min}}%"></i><u style="left:{{.Average}}%"></u></div></td></tr>{{end}}</table></div>
{{if .Summary.Common}}<h3 id="lh-failed"><span class="dot bad"></span>Failed audits, by how many pages they affect</h3>
<div class="wrap"><table><tr><th class="num">Pages</th><th>Audit</th><th>Category</th><th>Examples</th></tr>
{{range .Summary.Common}}<tr><td class="num">{{.Pages}}</td><td>{{.Title}} <span class="id">{{.ID}}</span></td><td>{{label .Category}}</td><td class="url">{{range .Examples}}{{path .}}<br>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{if $.PagesAttention}}<h3><span class="dot bad"></span>Pages that need attention, worst first</h3>{{template "pages" (pagesArg $.CatShort $.PagesAttention)}}{{end}}
{{if .Summary.Suggested}}<details class="fold"><summary>{{len .Summary.Suggested}} {{if eq (len .Summary.Suggested) 1}}suggestion{{else}}suggestions{{end}} that do not affect any score</summary>
<div class="wrap"><table><tr><th class="num">Pages</th><th>Suggestion</th><th>Category</th><th>Examples</th></tr>
{{range .Summary.Suggested}}<tr><td class="num">{{.Pages}}</td><td>{{.Title}} <span class="id">{{.ID}}</span></td><td>{{label .Category}}</td><td class="url">{{range .Examples}}{{path .}}<br>{{end}}</td></tr>{{end}}</table></div></details>{{end}}
{{if $.PagesFine}}<details class="fold"><summary>{{len $.PagesFine}} {{if eq (len $.PagesFine) 1}}page scores{{else}}pages score{{end}} 90 or more in every category</summary>{{template "pages" (pagesArg $.CatShort $.PagesFine)}}</details>{{end}}{{end}}
</main></body></html>
{{define "issues"}}<div class="wrap"><table><tr><th>Issue</th><th class="num">Found</th><th class="num">Pages</th></tr>
{{range .}}<tr id="issue-{{.ID}}"><td class="main"><b>{{.Title}}</b> <span class="id">{{.ID}}</span><div class="fix">{{.Why}}</div><div class="fix"><b>Fix</b> {{.Fix}}</div>
<details><summary>{{len .Items}} {{if eq (len .Items) 1}}finding{{else}}findings{{end}}{{if gt .Count (len .Items)}} of {{.Count}}{{end}}</summary><ul class="ev">{{range .Items}}<li><a href="{{.URL}}">{{path .URL}}</a>{{if .Target}} to {{.Target}}{{end}}{{if .Detail}} ({{.Detail}}){{end}}</li>{{end}}</ul></details></td>
<td class="num">{{.Count}}</td><td class="num">{{if .Pages}}{{.Pages}}{{else}}<span class="mut">–</span>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{define "checks"}}<div class="wrap"><table><tr><th>Check</th><th>Result</th><th>Category</th></tr>
{{range .}}<tr id="check-{{.ID}}"><td class="main"><b>{{.Name}}</b>{{if not .Scored}} <span class="mut">(optional)</span>{{end}}<div class="fix">{{.Message}}</div>{{if .Fix}}<div class="fix"><b>Fix</b> {{.Fix}} {{if .Spec}}<a href="{{.Spec}}">Reference</a>{{end}}</div>{{end}}
<details><summary>Evidence ({{len .Evidence}} steps, {{.DurationMs}} ms)</summary><ul class="ev">{{range .Evidence}}<li class="{{.Finding.Outcome}}"><b>{{.Label}}</b>{{if .Response}} ({{if .Response.Error}}{{.Response.Error}}{{else}}HTTP {{.Response.Status}}{{end}}){{end}}: {{.Finding.Summary}}</li>{{end}}</ul></details></td>
<td><span class="st {{.Status}}">{{if eq (print .Status) "pass"}}Pass{{else if eq (print .Status) "fail"}}Fail{{else if eq (print .Status) "unableToCheck"}}Not checked{{else}}Info{{end}}</span></td><td class="mut">{{.CategoryTitle}}</td></tr>{{end}}</table></div>{{end}}
{{define "pages"}}<div class="wrap"><table class="pages"><tr><th>Page</th>{{range .Cats}}<th class="num">{{.}}</th>{{end}}<th class="num">LCP</th><th class="num">TBT</th><th class="num">CLS</th></tr>
{{$n := len .Cats}}{{range .Pages}}<tr{{if or .Failed .Suggestions}} class="has-more"{{end}}><td class="page"><a class="path" href="{{.URL}}">{{.Path}}</a>{{if .Report}} <a class="mut small" href="{{.Report}}">Lighthouse report</a>{{end}}</td>
{{if .Error}}<td colspan="{{$n}}" class="bad">{{.Error}}</td><td></td><td></td><td></td>{{else}}
{{range .Cells}}<td class="num">{{if .Has}}<span class="chip {{scoreClass .Value}}">{{.Value}}</span>{{else}}-{{end}}</td>{{end}}
<td class="num">{{(index .Metrics "lcp").Display}}</td><td class="num">{{(index .Metrics "tbt").Display}}</td><td class="num">{{(index .Metrics "cls").Display}}</td>{{end}}</tr>
{{if or .Failed .Suggestions}}<tr class="more"><td colspan="99"><details><summary>{{if .Failed}}<span class="bad">{{len .Failed}} failed {{if eq (len .Failed) 1}}audit{{else}}audits{{end}}</span>{{end}}{{if and .Failed .Suggestions}}, {{end}}{{if .Suggestions}}{{len .Suggestions}} {{if eq (len .Suggestions) 1}}suggestion{{else}}suggestions{{end}}{{end}}</summary>
{{if .Failed}}<h4>Failed audits <span class="mut">(these lower the score)</span></h4>{{range .Failed}}<div class="audit"><b>{{.Title}}</b> <span class="mut">{{label .Category}}{{if .Display}} · {{.Display}}{{end}}</span>{{if .Findings}}<pre class="findings">{{range .Findings}}{{.}}
{{end}}</pre>{{end}}</div>{{end}}{{end}}
{{if .Suggestions}}<h4>Suggestions <span class="mut">(no effect on the score)</span></h4>{{range .Suggestions}}<div class="audit"><b>{{.Title}}</b> <span class="mut">{{label .Category}}{{if .Display}} · {{.Display}}{{end}}</span>{{if .Findings}}<pre class="findings">{{range .Findings}}{{.}}
{{end}}</pre>{{end}}</div>{{end}}{{end}}
</details></td></tr>{{end}}{{end}}
</table></div>{{end}}
`))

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
			attention := pg.Error != "" || len(pg.Failed) > 0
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
