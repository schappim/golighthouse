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
}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>golighthouse report: {{.URL}}</title>
<style>
:root{--bg:#fbfbfa;--fg:#1c1d1f;--mut:#63666b;--line:#e3e3df;--card:#fff;--good:#0a7d3c;--mid:#a66300;--bad:#c22a1f;--goodbg:#e4f5ea;--midbg:#fbefd8;--badbg:#fbe4e1}
@media (prefers-color-scheme:dark){:root{--bg:#15171a;--fg:#e8e9ea;--mut:#9a9da2;--line:#2c2f34;--card:#1c1f23;--good:#5bd08a;--mid:#f0b45a;--bad:#ff8378;--goodbg:#143222;--midbg:#3a2c10;--badbg:#431c18}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif}
main{max-width:1120px;margin:0 auto;padding:32px 20px 80px}
h1{font-size:24px;margin:0 0 4px}h2{font-size:19px;margin:44px 0 12px;padding-top:20px;border-top:1px solid var(--line)}h3{font-size:15px;margin:26px 0 8px}
p.meta,.mut{color:var(--mut)}a{color:inherit}
.tiles{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px;margin:16px 0}
.tile{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:14px 16px}
.tile b{display:block;font-size:28px;line-height:1.2}.tile span{color:var(--mut);font-size:13px}
.good{color:var(--good)}.mid{color:var(--mid)}.bad{color:var(--bad)}
.chip{display:inline-block;min-width:38px;text-align:center;padding:1px 8px;border-radius:999px;font-weight:600;font-variant-numeric:tabular-nums}
.chip.good{background:var(--goodbg)}.chip.mid{background:var(--midbg)}.chip.bad{background:var(--badbg)}
.st{font-weight:600;white-space:nowrap}.st.pass{color:var(--good)}.st.fail{color:var(--bad)}.st.neutral,.st.unableToCheck{color:var(--mut)}
table{width:100%;border-collapse:collapse;background:var(--card);border:1px solid var(--line);border-radius:10px;overflow:hidden}
th,td{text-align:left;padding:8px 12px;border-bottom:1px solid var(--line);vertical-align:top}
th{font-size:12px;text-transform:uppercase;letter-spacing:.04em;color:var(--mut);font-weight:600}tr:last-child td{border-bottom:0}
td.num,th.num{text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}
td.url{word-break:break-all;font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:13px}
details{margin-top:4px}summary{cursor:pointer;color:var(--mut);font-size:13px}
ul.ev{margin:6px 0 0;padding-left:18px;font-size:13px;color:var(--mut)}ul.ev li.positive{color:var(--good)}ul.ev li.negative{color:var(--bad)}
.fix{margin-top:6px;font-size:13px}.fail-box{border:1px solid var(--bad);background:var(--badbg);border-radius:10px;padding:12px 16px;margin:16px 0}
.wrap{overflow-x:auto}
</style></head><body><main>
<h1>golighthouse report</h1>
<p class="meta"><a href="{{.URL}}">{{.URL}}</a> · {{.GeneratedAt}} · golighthouse {{.Version}}</p>
<p class="mut">Fix list for a coding agent, with the evidence for every failure and suggestion: <a href="fixes.md">fixes.md</a></p>
{{if .Failures}}<div class="fail-box"><b>Result: failed</b><ul>{{range .Failures}}<li>{{.}}</li>{{end}}</ul></div>{{end}}
<div class="tiles">
{{with .Agent}}<div class="tile"><b class="{{scoreClass .Score}}">{{.Score}}</b><span>Agent readiness score</span></div>
<div class="tile"><b>{{.Level}}<span style="font-size:15px"> / 5</span></b><span>{{.LevelName}}</span></div>{{end}}
{{with .Audit}}<div class="tile"><b class="{{scoreClass .Health}}">{{.Health}}</b><span>Site health ({{.Errors}} errors, {{.Warnings}} warnings)</span></div>{{end}}
{{with .Lighthouse}}{{range .Summary.Categories}}<div class="tile"><b class="{{scoreClass .Average}}">{{.Average}}</b><span>{{.Category}} (avg of {{.Pages}})</span></div>{{end}}{{end}}
{{with .Discovery}}<div class="tile"><b>{{len .Pages}}</b><span>pages ({{.Source}})</span></div>{{end}}
</div>

{{with .Agent}}<h2>Agent readiness</h2>
{{with .NextLevel}}<p class="mut">Next level ({{.Level}}, {{.Name}}): {{join .Requirements "; "}}</p>{{end}}
<div class="wrap"><table><tr><th>Category</th><th class="num">Passed</th><th class="num">Score</th></tr>
{{range .Categories}}<tr><td>{{.Title}}{{if .Optional}} <span class="mut">(optional, not in the score)</span>{{end}}</td><td class="num">{{.Passed}}/{{.Total}}</td><td class="num">{{if .Score}}<span class="chip {{scoreClass (deref .Score)}}">{{deref .Score}}</span>{{else}}<span class="mut">n/a</span>{{end}}</td></tr>{{end}}
</table></div>
<h3>Checks</h3>
<div class="wrap"><table><tr><th>Check</th><th>Category</th><th>Result</th><th>Detail</th></tr>
{{range $.Checks}}<tr><td>{{.Name}}{{if not .Scored}} <span class="mut">(optional)</span>{{end}}</td><td>{{.CategoryTitle}}</td>
<td><span class="st {{.Status}}">{{if eq (print .Status) "pass"}}✓ pass{{else if eq (print .Status) "fail"}}✗ fail{{else if eq (print .Status) "unableToCheck"}}not checked{{else}}info{{end}}</span></td>
<td>{{.Message}}{{if .Fix}}<div class="fix"><b>Fix:</b> {{.Fix}} {{if .Spec}}<a href="{{.Spec}}">Reference</a>{{end}}</div>{{end}}
<details><summary>Evidence ({{len .Evidence}} steps, {{.DurationMs}} ms)</summary><ul class="ev">{{range .Evidence}}<li class="{{.Finding.Outcome}}"><b>{{.Label}}</b>{{if .Response}} ({{if .Response.Error}}{{.Response.Error}}{{else}}HTTP {{.Response.Status}}{{end}}){{end}}: {{.Finding.Summary}}</li>{{end}}</ul></details></td></tr>{{end}}
</table></div>
{{with .Pages}}<h3>Per-page agent checks</h3>
<p>Markdown negotiation on {{.Markdown}} of {{.Reachable}} pages · Markdown alternate link on {{.MarkdownAlt}} · agent-useful Link headers on {{.LinkHeaders}}{{if .WebMCPChecked}} · WebMCP tools on {{.WebMCP}} of {{.WebMCPChecked}}{{end}}.</p>
<div class="wrap"><table><tr><th>Page</th><th>Markdown</th><th>Alternate</th><th>Link relations</th>{{if .WebMCPChecked}}<th class="num">WebMCP tools</th>{{end}}</tr>
{{range $.PageChecks}}<tr><td class="url"><a href="{{.URL}}">{{path .URL}}</a></td>{{if .Error}}<td colspan="4" class="bad">{{.Error}}</td>{{else}}<td>{{if .Markdown}}<span class="st pass">✓</span>{{else}}<span class="st fail">✗</span>{{end}}</td><td>{{if .MarkdownAlt}}✓{{else}}<span class="mut">-</span>{{end}}</td><td>{{join .LinkRelations ", "}}</td>{{if .WebMCPTools}}<td class="num">{{deref .WebMCPTools}}</td>{{end}}{{end}}</tr>{{end}}
</table></div>{{end}}{{end}}

{{with .Audit}}<h2>Site audit</h2>
<p class="mut">Health {{.Health}}/100 · {{.Pages}} pages audited · {{.Errors}} errors, {{.Warnings}} warnings, {{.Notices}} notices · {{.LinksChecked}} links and files checked.
Each kind of error on a page costs it 25 points and each kind of warning 5; notices are for information.{{if .Sampled}} Only part of the site was audited, so click depth and orphaned pages were not checked.{{end}}{{range .Notes}} {{.}}{{end}}</p>
{{if .Issues}}<div class="wrap"><table><tr><th>Severity</th><th>Issue</th><th class="num">Found</th><th class="num">Pages</th><th>Where</th></tr>
{{range .Issues}}<tr><td><span class="chip {{sevClass .Severity}}">{{.Severity}}</span></td>
<td>{{.Title}} <span class="mut">{{.ID}}</span><div class="fix"><b>Why:</b> {{.Why}}<br><b>Fix:</b> {{.Fix}}</div></td>
<td class="num">{{.Count}}</td><td class="num">{{.Pages}}</td>
<td><details><summary>{{len .Items}} {{if eq (len .Items) 1}}finding{{else}}findings{{end}}{{if gt .Count (len .Items)}} of {{.Count}}{{end}}</summary><ul class="ev">{{range .Items}}<li><a href="{{.URL}}">{{path .URL}}</a>{{if .Target}} → {{.Target}}{{end}}{{if .Detail}} ({{.Detail}}){{end}}</li>{{end}}</ul></details></td></tr>{{end}}</table></div>
{{else}}<p>No issues found.</p>{{end}}
{{if .NotChecked}}<details><summary>{{len .NotChecked}} issues not checked</summary><ul class="ev">{{range .NotChecked}}<li>{{.Title}}: {{.Reason}}</li>{{end}}</ul></details>{{end}}{{end}}
{{with .Lighthouse}}<h2>Lighthouse</h2>
<p class="mut">{{.Summary.Audited}} pages audited ({{.Summary.Preset}}){{if .Summary.Failed}}, {{.Summary.Failed}} could not be audited{{end}}. Worst pages first.</p>
<div class="wrap"><table><tr><th>Category</th><th class="num">Average</th><th class="num">Median</th><th class="num">Min</th><th class="num">Max</th></tr>
{{range .Summary.Categories}}<tr><td>{{.Category}}</td><td class="num"><span class="chip {{scoreClass .Average}}">{{.Average}}</span></td><td class="num">{{.Median}}</td><td class="num">{{.Min}}</td><td class="num">{{.Max}}</td></tr>{{end}}</table></div>
{{if .Summary.Suggested}}<h3>Most common suggestions</h3>
<p class="mut">Lighthouse insights and diagnostics. They do not affect any score.</p>
<div class="wrap"><table><tr><th class="num">Pages</th><th>Category</th><th>Suggestion</th><th>Examples</th></tr>
{{range .Summary.Suggested}}<tr><td class="num">{{.Pages}}</td><td>{{.Category}}</td><td>{{.Title}} <span class="mut">{{.ID}}</span></td><td class="url">{{range .Examples}}{{path .}}<br>{{end}}</td></tr>{{end}}</table></div>{{end}}
{{if .Summary.Common}}<h3>Most common failed audits</h3>
<p class="mut">These lower the category score.</p>
<div class="wrap"><table><tr><th class="num">Pages</th><th>Category</th><th>Audit</th><th>Example</th></tr>
{{range .Summary.Common}}<tr><td class="num">{{.Pages}}</td><td>{{.Category}}</td><td>{{.Title}} <span class="mut">{{.ID}}</span></td><td class="url">{{range .Examples}}{{path .}}<br>{{end}}</td></tr>{{end}}</table></div>{{end}}
<h3>Pages</h3>
<div class="wrap"><table><tr><th>Page</th>{{range $.CatShort}}<th class="num">{{.}}</th>{{end}}<th class="num">LCP</th><th class="num">TBT</th><th class="num">CLS</th><th>Failed audits</th><th>Suggestions</th></tr>
{{range $.Pages}}<tr><td class="url"><a href="{{.URL}}">{{.Path}}</a>{{if .Report}}<br><a class="mut" href="{{.Report}}">Lighthouse report</a>{{end}}</td>
{{if .Error}}<td colspan="{{len $.CatShort}}" class="bad">{{.Error}}</td><td></td><td></td><td></td><td></td>{{else}}
{{range .Cells}}<td class="num">{{if .Has}}<span class="chip {{scoreClass .Value}}">{{.Value}}</span>{{else}}-{{end}}</td>{{end}}
<td class="num">{{(index .Metrics "lcp").Display}}</td><td class="num">{{(index .Metrics "tbt").Display}}</td><td class="num">{{(index .Metrics "cls").Display}}</td>
<td>{{if .Failed}}<details><summary>{{len .Failed}} failed</summary><ul class="ev">{{range .Failed}}<li>{{.Category}}: {{.Title}}{{if .Display}} ({{.Display}}){{end}}{{if .Findings}}<ul class="ev">{{range .Findings}}<li>{{.}}</li>{{end}}</ul>{{end}}</li>{{end}}</ul></details>{{else}}<span class="mut">none</span>{{end}}</td>
<td>{{if .Suggestions}}<details><summary>{{len .Suggestions}} {{if eq (len .Suggestions) 1}}suggestion{{else}}suggestions{{end}}</summary><ul class="ev">{{range .Suggestions}}<li>{{.Category}}: {{.Title}}{{if .Display}} ({{.Display}}){{end}}{{if .Findings}}<ul class="ev">{{range .Findings}}<li>{{.}}</li>{{end}}</ul>{{end}}</li>{{end}}</ul></details>{{else}}<span class="mut">none</span>{{end}}</td>{{end}}</tr>{{end}}
</table></div>{{end}}
</main></body></html>
`))

// HTML renders the whole report as one self-contained page.
func HTML(site *Site) ([]byte, error) {
	data := htmlData{Site: site}
	if site.Agent != nil {
		for _, res := range site.Agent.Ordered() {
			data.Checks = append(data.Checks, htmlCheck{Result: res, CategoryTitle: agentready.CategoryTitle(res.Category)})
		}
		if site.Agent.Pages != nil {
			data.PageChecks = site.Agent.Pages.Results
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
		}
	}
	var buf bytes.Buffer
	if err := htmlTmpl.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
