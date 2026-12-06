package report

// htmlSource is the HTML report. It answers four questions in order: how
// healthy is the site, what needs attention, how to fix it, and what the
// evidence is. Every problem, whichever part of the scan found it, is shown
// with the same "finding" component, and technical detail stays folded away.
const htmlSource = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Website health report: {{.URL}}</title>
<link rel="icon" href="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'%3E%3Cpath fill='%231d5fbf' d='M13 13h6l2.5 16h-11zM12.5 7h7v4.5h-7zM16 2.5l4.5 3.5h-9z'/%3E%3C/svg%3E">
<style>
:root{--bg:#f4f5f7;--card:#fff;--soft:#f6f7f9;--line:#e3e5e9;--fg:#0e1014;--mut:#5c6068;--hue:#1d5fbf;
--good:#008800;--mid:#c33300;--bad:#cc0000;--goodc:#00cc66;--midc:#ffaa33;--badc:#ff3333;--goodbg:#e5faef;--midbg:#fff6ea;--badbg:#ffebeb;--track:#e9ebee}
@media (prefers-color-scheme:dark){:root{--bg:#000;--card:#111;--soft:#191919;--line:#2a2a2a;--fg:#fff;--mut:#b4b4b4;--hue:#6ea8ff;
--good:#00cc66;--mid:#ffaa33;--bad:#ff5c5c;--goodc:#00cc66;--midc:#ffaa33;--badc:#ff3333;--goodbg:#0b2a1a;--midbg:#33240c;--badbg:#331313;--track:#262626}}
*{box-sizing:border-box}html{scroll-behavior:smooth}
body{margin:0;background:var(--bg);color:var(--fg);font:15px/24px Inter,-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",sans-serif;-webkit-text-size-adjust:100%}
a{color:inherit;text-underline-offset:3px;text-decoration-color:var(--line)}a:hover{text-decoration-color:currentColor}
a:focus-visible,summary:focus-visible{outline:2px solid var(--hue);outline-offset:2px;border-radius:4px}
h1,h2,h3,h4,p,ul,ol{margin:0}ul,ol{padding:0;list-style:none}
.good{color:var(--good)}.mid{color:var(--mid)}.bad{color:var(--bad)}.mut{color:var(--mut)}
.ic{flex:none;width:18px;height:18px;fill:none;stroke:currentColor;stroke-width:1.6;stroke-linecap:round;stroke-linejoin:round}
code,.mono{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:13px}
code{background:var(--soft);padding:1px 5px;border-radius:4px}

/* Navigation: each section with its state. */
.bar{position:sticky;top:0;z-index:2;background:var(--card);border-bottom:1px solid var(--line)}
.bar div{max-width:1040px;height:52px;margin:0 auto;padding:0 24px;scrollbar-width:none;display:flex;align-items:center;gap:4px;white-space:nowrap;overflow-x:auto}
.bar .brand{font-weight:600;margin-right:auto;display:flex;align-items:center;gap:8px;padding-right:16px}
.bar a{display:inline-flex;align-items:center;gap:8px;padding:6px 10px;border-radius:6px;color:var(--mut);text-decoration:none;font-size:14px}
.bar a:hover,.bar a.on{color:var(--fg);background:var(--soft)}.bar a.on{font-weight:500}
.dot{width:9px;height:9px;border-radius:50%;background:var(--goodc);flex:none}.dot.mid{background:var(--midc);border-radius:1px}.dot.bad{background:var(--badc);border-radius:0;clip-path:polygon(50% 0,100% 100%,0 100%)}
.bar a b{font-weight:500;font-variant-numeric:tabular-nums}

main{max-width:1040px;margin:0 auto;padding:40px 24px 96px}
section{background:var(--card);border:1px solid var(--line);border-radius:14px;padding:32px;margin-top:20px;scroll-margin-top:68px}

/* 1. How healthy is the site? */
.hero{padding:0;border:0;background:none;margin:0}
.hero .site{color:var(--mut);font-size:14px;overflow-wrap:anywhere}
.hero h1{font-size:34px;line-height:40px;font-weight:650;letter-spacing:-.02em;margin-top:6px;max-width:30ch}
.hero .sum{font-size:17px;line-height:26px;color:var(--mut);margin-top:10px;max-width:60ch}
.scores{display:grid;grid-template-columns:repeat(auto-fit,minmax(130px,1fr));gap:8px;margin-top:28px;background:var(--card);border:1px solid var(--line);border-radius:14px;padding:24px 12px}
.scores a{display:flex;flex-direction:column;align-items:center;gap:10px;text-decoration:none;text-align:center;padding:4px;border-radius:10px}
.scores a:hover{background:var(--soft)}
.scores span{font-size:14px;font-weight:500}.scores small{display:block;font-size:12px;font-weight:400;color:var(--mut);line-height:16px}
.ring{display:block}.ring .tr{stroke:var(--track)}.ring text{font-weight:650;fill:var(--fg);font-variant-numeric:tabular-nums}
.ring.good .va{stroke:var(--goodc)}.ring.mid .va{stroke:var(--midc)}.ring.bad .va{stroke:var(--badc)}
.ring .in{fill:var(--goodc);fill-opacity:.1}.ring.mid .in{fill:var(--midc)}.ring.bad .in{fill:var(--badc)}
.ring.good text{fill:var(--good)}.ring.mid text{fill:var(--mid)}.ring.bad text{fill:var(--bad)}
.ring .of{font-weight:400;fill:var(--mut)}

/* Section head: title, state, summary. */
.head{display:flex;align-items:baseline;justify-content:space-between;gap:16px;flex-wrap:wrap}
h2{font-size:26px;line-height:32px;font-weight:650;letter-spacing:-.015em}
.state{display:inline-flex;align-items:center;gap:6px;font-weight:500;font-size:15px}.state .ic{align-self:center}
.lead{display:flex;align-items:center;gap:28px;margin-top:24px;flex-wrap:wrap}
.lead h3{font-size:24px;line-height:30px;font-weight:650;letter-spacing:-.01em}
.lead p{color:var(--mut);font-size:16px;margin-top:4px}
.tally{display:flex;gap:18px;flex-wrap:wrap;margin-top:10px;font-weight:500}
.tally span{display:inline-flex;align-items:center;gap:6px}
.rule{border:0;border-top:1px solid var(--line);margin:28px 0 0}
.sub{font-size:13px;font-weight:600;color:var(--mut);margin-top:28px}

/* Category rows: a name, a count and a line that fills. */
.cats li{padding-top:16px}
.cats div{display:flex;align-items:baseline;gap:12px}.cats span{flex:1;font-weight:500}
.cats em{font-style:normal;color:var(--mut);font-variant-numeric:tabular-nums}.cats b{font-weight:600;min-width:52px;text-align:right;font-variant-numeric:tabular-nums}
.line{height:4px;border-radius:2px;background:var(--track);margin-top:8px;overflow:hidden}.line i{display:block;height:100%;background:var(--goodc)}
.line.mid i{background:var(--midc)}.line.bad i{background:var(--badc)}.line.hue i{background:var(--hue)}

/* Big figures. */
.figs{display:grid;grid-template-columns:repeat(auto-fit,minmax(180px,1fr));gap:24px;margin-top:28px}
.figs b{display:block;font-size:34px;line-height:40px;font-weight:650;letter-spacing:-.02em;font-variant-numeric:tabular-nums}
.figs span{color:var(--mut)}
.foot{color:var(--mut);font-size:14px;margin-top:24px}
.rings{display:grid;grid-template-columns:repeat(auto-fit,minmax(140px,1fr));gap:16px;margin-top:28px;text-align:center}
.rings div{display:flex;flex-direction:column;align-items:center;gap:10px;font-weight:500}.rings small{display:block;font-weight:400;font-size:13px;color:var(--mut)}

/* 2 and 3. A finding: what is wrong, why it matters, how to fix it. One component for every kind. */
.findings{margin-top:8px}
.finding{display:grid;grid-template-columns:22px minmax(0,1fr);gap:0 14px;padding:22px 0;border-top:1px solid var(--line);scroll-margin-top:68px}
.findings .finding:first-child{border-top:0}
.finding:target{background:var(--soft);margin:0 -16px;padding-left:16px;padding-right:16px;border-radius:10px;border-top-color:transparent}
.finding.bad,.finding.mid,.finding.good,.finding.info{color:var(--fg)}
.finding>.ic{margin-top:3px;width:22px;height:22px}.finding.bad>.ic{color:var(--bad)}.finding.mid>.ic{color:var(--mid)}.finding.info>.ic{color:var(--mut)}.finding.good>.ic{color:var(--good)}
.ftop{display:flex;align-items:flex-start;justify-content:space-between;gap:16px}
.finding h4{font-size:17px;line-height:26px;font-weight:600}
.pill{flex:none;font-size:13px;line-height:24px;font-weight:500;padding:0 10px;border-radius:999px;background:var(--soft);color:var(--mut);white-space:nowrap}
.bad .pill{background:var(--badbg);color:var(--bad)}.mid .pill{background:var(--midbg);color:var(--mid)}.good .pill{background:var(--goodbg);color:var(--good)}
.what{color:var(--mut);margin-top:2px;max-width:70ch}
.fixit{margin-top:8px;max-width:70ch;white-space:pre-line}.fixit b{font-weight:600}
.reach{display:flex;align-items:center;gap:12px;margin-top:10px;font-size:14px;color:var(--mut);font-variant-numeric:tabular-nums}
.reach .line{flex:0 0 160px;margin:0}
details.tech{margin-top:12px}
details.tech>summary,details.more>summary{display:inline-flex;align-items:center;gap:8px;list-style:none;cursor:pointer;font-size:14px;font-weight:500;line-height:20px;padding:7px 14px;border:1px solid var(--line);border-radius:999px;background:var(--card)}
details>summary::-webkit-details-marker{display:none}
details>summary:hover{border-color:var(--mut)}
summary .chev{width:14px;height:14px;transition:transform .15s}details[open]>summary .chev{transform:rotate(180deg)}
.techbody{margin-top:12px;padding:16px;background:var(--soft);border-radius:10px;font-size:14px;line-height:22px;overflow-wrap:anywhere}
.techbody dt{font-size:12px;font-weight:600;color:var(--mut);margin-top:12px}.techbody dt:first-child{margin-top:0}.techbody dd{margin:2px 0 0}
.techbody li{padding:3px 0}.techbody li.negative{color:var(--bad)}.techbody li.positive{color:var(--good)}
.techbody pre{margin:6px 0 0;white-space:pre-wrap;font:12px/18px ui-monospace,SFMono-Regular,Menlo,monospace;color:var(--mut)}
details.more{margin-top:20px}details.more>.findings,details.more>.list,details.more>.tablewrap{margin-top:12px}
.list{columns:2;column-gap:32px;font-size:14px;color:var(--mut)}.list li{display:flex;gap:8px;align-items:center;padding:3px 0;break-inside:avoid}.list .ic{width:16px;height:16px;color:var(--good)}.list.skip .ic{color:var(--mut)}

/* What needs attention: a short list that links to the findings. */
.todo li{border-top:1px solid var(--line)}.todo li:first-child{border-top:0}
.todo a{display:grid;grid-template-columns:22px minmax(0,1fr) auto;gap:14px;align-items:center;padding:14px 0;text-decoration:none}
.todo a:hover b{text-decoration:underline;text-underline-offset:3px}
.todo b{font-weight:600;font-size:16px;display:block}.todo span{color:var(--mut);font-size:14px;display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.todo em{font-style:normal;font-size:13px;color:var(--mut);white-space:nowrap}
.todo .ic{width:22px;height:22px;color:var(--bad)}
.allgood{display:flex;align-items:center;gap:12px;font-size:17px;font-weight:500}.allgood .ic{width:24px;height:24px;color:var(--good)}
.failbox{margin-top:20px;padding:14px 18px;border-radius:10px;background:var(--badbg);color:var(--bad)}.failbox li{list-style:disc;margin-left:18px}

/* Tables are for per-page figures only. */
.tablewrap{overflow-x:auto;margin-top:12px}
table{width:100%;border-collapse:collapse;font-size:14px}
th,td{text-align:left;padding:10px 12px 10px 0;border-top:1px solid var(--line);vertical-align:top}
th{border-top:0;font-size:12px;font-weight:500;color:var(--mut);white-space:nowrap}
td.num,th.num{text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap;padding-right:0;padding-left:16px}
td.page{width:100%;min-width:260px;overflow-wrap:anywhere}td.page a{font-weight:500}td.page small{display:block;font-size:13px}
.chip{display:inline-block;min-width:38px;text-align:center;padding:0 8px;border-radius:999px;font-size:13px;line-height:22px;font-weight:600;font-variant-numeric:tabular-nums}
.chip.good{background:var(--goodbg);color:var(--good)}.chip.mid{background:var(--midbg);color:var(--mid)}.chip.bad{background:var(--badbg);color:var(--bad)}
tr.detail td{border-top:0;padding-top:0}
abbr{text-decoration:underline dotted;text-underline-offset:3px;cursor:help}
footer{color:var(--mut);font-size:13px;margin-top:28px;text-align:center}
@media (max-width:640px){main{padding:24px 16px 64px}section{padding:22px 18px;border-radius:12px}.hero h1{font-size:28px;line-height:34px}h2{font-size:22px}.lead{gap:18px}.lead h3{font-size:20px;line-height:26px}.list{columns:1}.bar div{padding:0 16px}.todo a{grid-template-columns:22px minmax(0,1fr)}.todo em{display:none}.scores{grid-template-columns:repeat(3,1fr)}.reach .line{flex-basis:90px}}
</style></head><body>
<svg width="0" height="0" style="position:absolute" aria-hidden="true"><defs>
<symbol id="i-error" viewBox="0 0 18 18"><circle cx="9" cy="9" r="7"/><path d="M9 5.5v4.2M9 12.4v.2"/></symbol>
<symbol id="i-warn" viewBox="0 0 18 18"><path d="M9 2.8l6.8 11.9H2.2zM9 7.5v3.2M9 12.6v.2"/></symbol>
<symbol id="i-info" viewBox="0 0 18 18"><circle cx="9" cy="9" r="7"/><path d="M9 8.3v4.2M9 5.6v.2"/></symbol>
<symbol id="i-ok" viewBox="0 0 18 18"><circle cx="9" cy="9" r="7"/><path d="M5.9 9.3l2.1 2.1 4.1-4.5"/></symbol>
<symbol id="i-skip" viewBox="0 0 18 18"><circle cx="9" cy="9" r="7"/><path d="M6 9h6"/></symbol>
<symbol id="i-chev" viewBox="0 0 14 14"><path d="M3 5l4 4 4-4"/></symbol>
<symbol id="i-file" viewBox="0 0 18 18"><path d="M5 2.5h5.5L14 6v9.5H5zM10.5 2.5V6H14M7.5 9.5h4M7.5 12.2h4"/></symbol>
</defs></svg>
<nav class="bar"><div><span class="brand"><svg width="22" height="22" viewBox="0 0 32 32" aria-hidden="true"><path fill="currentColor" d="M13 13h6l2.5 16h-11zM12.5 7h7v4.5h-7zM16 2.5l4.5 3.5h-9z"/><path fill="none" stroke="var(--hue)" stroke-width="2" stroke-linecap="round" d="M10 8.2L3 6M10 10.4L3 13M22 8.2l7-2.2M22 10.4l7 2.6"/></svg>golighthouse</span>
<a href="#overview">Overview</a>
{{if .Audit}}<a href="#audit"><i class="dot {{.AuditState.Class}}"></i>Site audit{{if .Audit.Errors}} <b>{{.Audit.Errors}}</b>{{end}}</a>{{end}}
{{if .Agent}}<a href="#agent"><i class="dot {{.AgentState.Class}}"></i>Agent readiness{{if .AgentFailed}} <b>{{.AgentFailed}}</b>{{end}}</a>{{end}}
{{if .Quantum}}<a href="#quantum"><i class="dot {{.QuantumState.Class}}"></i>Quantum{{if .QuantumScoredFailed}} <b>{{.QuantumScoredFailed}}</b>{{end}}</a>{{end}}
{{if .Lighthouse}}<a href="#lighthouse"><i class="dot {{.LHState.Class}}"></i>Lighthouse{{if .PagesAttention}} <b>{{len .PagesAttention}}</b>{{end}}</a>{{end}}
<a href="fixes.md"><svg class="ic"><use href="#i-file"/></svg>Fix list</a></div></nav>
<main>
<section class="hero" id="overview">
<p class="site"><a href="{{.URL}}">{{.URL}}</a> · {{when .GeneratedAt}}</p>
<h1>{{.Headline}}</h1>
<p class="sum">{{.Verdict}}</p>
{{if .Failures}}<div class="failbox"><b>This run did not meet its thresholds</b><ul>{{range .Failures}}<li>{{.}}</li>{{end}}</ul></div>{{end}}
<div class="scores">
{{with .Audit}}<a href="#audit">{{ring .Health 96}}<span>Site health<small>{{rating .Health}}</small></span></a>{{end}}
{{with .Agent}}<a href="#agent">{{ring .Score 96}}<span>Agent readiness<small>{{rating .Score}}</small></span></a>{{end}}
{{with .Quantum}}{{if .Reachable}}<a href="#quantum">{{ring .Score 96}}<span>Quantum readiness<small>{{.Headline}}</small></span></a>{{end}}{{end}}
{{with .Lighthouse}}{{range .Summary.Categories}}<a href="#lighthouse">{{ring .Average 96}}<span>{{label .Category}}<small>{{rating .Average}}</small></span></a>{{end}}{{end}}
</div>
</section>

<section id="attention">
<div class="head"><h2>What needs attention</h2>{{if .Priorities}}<span class="state bad">{{plural .PriorityTotal "problem" "problems"}}</span>{{end}}</div>
{{if .Priorities}}<ol class="todo">{{range .Priorities}}<li><a href="{{.Href}}"><svg class="ic"><use href="#i-error"/></svg><div><b>{{.Title}}</b><span>{{.Detail}}</span></div><em>{{.Area}}</em></a></li>{{end}}</ol>
{{if .MoreToFix}}<p class="foot">and {{.MoreToFix}} more, listed in the sections below.</p>{{end}}
<p class="foot">Handing this to a coding agent? <a href="fixes.md">The fix list</a> has every item with its evidence and a command to confirm the fix.</p>
{{else}}<p class="allgood" style="margin-top:20px"><svg class="ic"><use href="#i-ok"/></svg>Nothing is broken. Warnings and optional improvements are listed below.</p>{{end}}
</section>

{{with .Audit}}<section id="audit">
<div class="head"><h2>Site audit</h2><span class="state {{$.AuditState.Class}}"><svg class="ic"><use href="#i-{{$.AuditState.Icon}}"/></svg>{{$.AuditState.Label}}</span></div>
<div class="lead">{{ring .Health 132}}<div><h3>{{$.AuditState.Headline}}</h3><p>{{$.AuditState.Sub}}</p>
<div class="tally"><span class="{{if .Errors}}bad{{else}}mut{{end}}"><svg class="ic"><use href="#i-error"/></svg>{{plural .Errors "error" "errors"}}</span><span class="{{if .Warnings}}mid{{else}}mut{{end}}"><svg class="ic"><use href="#i-warn"/></svg>{{plural .Warnings "warning" "warnings"}}</span><span class="good"><svg class="ic"><use href="#i-ok"/></svg>{{len .Passed}} checks passed</span></div></div></div>
{{if or $.AuditErrors $.AuditWarnings}}<hr class="rule">{{end}}
{{if $.AuditErrors}}<p class="sub">Errors: broken, fix these first</p><div class="findings">{{template "issues" (issuesArg $.AuditErrors .Pages "bad" "Error")}}</div>{{end}}
{{if $.AuditWarnings}}<p class="sub">Warnings: working, but worth fixing</p><div class="findings">{{template "issues" (issuesArg $.AuditWarnings .Pages "mid" "Warning")}}</div>{{end}}
{{if $.AuditNotices}}<details class="more"><summary>{{plural (len $.AuditNotices) "notice" "notices"}}, for information only<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="findings">{{template "issues" (issuesArg $.AuditNotices .Pages "info" "Notice")}}</div></details>{{end}}
<details class="more"><summary>{{len .Passed}} checks passed{{if .NotChecked}}, {{len .NotChecked}} not run{{end}}<svg class="ic chev"><use href="#i-chev"/></svg></summary>
<ul class="list">{{range .Passed}}<li><svg class="ic"><use href="#i-ok"/></svg>{{issueTitle .}}</li>{{end}}</ul>
{{if .NotChecked}}<p class="sub">Not run</p><ul class="list skip" style="columns:1;margin-top:8px">{{range .NotChecked}}<li><svg class="ic"><use href="#i-skip"/></svg><span>{{.Title}}: {{.Reason}}</span></li>{{end}}</ul>{{end}}</details>
<p class="foot">{{.Pages}} pages audited · {{.LinksChecked}} links and files checked{{if .Sampled}} · part of the site only{{end}}. Health is the average page score: each kind of error on a page costs 25 points, each kind of warning 5.</p>
</section>{{end}}

{{with .Agent}}<section id="agent">
<div class="head"><h2>Agent readiness</h2><span class="state {{$.AgentState.Class}}">{{.LevelName}} · Level {{.Level}}</span></div>
<div class="lead">{{ring .Score 132}}<div><h3>{{$.AgentState.Headline}}</h3><p>{{$.AgentState.Sub}}</p>
<div class="tally"><span class="good"><svg class="ic"><use href="#i-ok"/></svg>{{len $.ChecksPassed}} passed</span><span class="{{if $.ChecksFailed}}bad{{else}}mut{{end}}"><svg class="ic"><use href="#i-error"/></svg>{{len $.ChecksFailed}} failed</span></div></div></div>
<hr class="rule">
<ul class="cats">{{range .Categories}}{{if .Score}}<li><div><span>{{.Title}}</span><em>{{.Passed}} of {{.Total}}</em><b>{{deref .Score}}%</b></div><div class="line {{scoreClass (deref .Score)}}"><i style="width:{{deref .Score}}%"></i></div></li>{{end}}{{end}}</ul>
{{if $.ChecksFailed}}<hr class="rule"><div class="findings">{{template "checks" (checksArg $.ChecksFailed "bad")}}</div>{{end}}
{{with .NextLevel}}<p class="foot">To reach level {{.Level}} ({{.Name}}): {{join .Requirements "; "}}.</p>{{end}}
{{if $.ChecksPassed}}<details class="more"><summary>{{len $.ChecksPassed}} passed checks<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="findings">{{template "checks" (checksArg $.ChecksPassed "good")}}</div></details>{{end}}
{{if $.ChecksOther}}<details class="more"><summary>{{len $.ChecksOther}} for information or not run<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="findings">{{template "checks" (checksArg $.ChecksOther "info")}}</div></details>{{end}}
{{with .Pages}}<details class="more"><summary>Every page: Markdown for agents on {{.Markdown}} of {{.Reachable}}<svg class="ic chev"><use href="#i-chev"/></svg></summary>
<div class="tablewrap"><table><tr><th>Page</th><th>Markdown</th><th>Markdown link</th><th>Link relations</th>{{if .WebMCPChecked}}<th class="num">WebMCP tools</th>{{end}}</tr>
{{range $.PageChecks}}<tr><td class="page"><a href="{{.URL}}">{{path .URL}}</a></td>{{if .Error}}<td colspan="4" class="bad">{{.Error}}</td>{{else}}<td>{{if .Markdown}}<span class="good">Yes</span>{{else}}<span class="bad">No</span>{{end}}</td><td>{{if .MarkdownAlt}}Yes{{else}}<span class="mut">No</span>{{end}}</td><td class="mut">{{join .LinkRelations ", "}}</td>{{if .WebMCPTools}}<td class="num">{{deref .WebMCPTools}}</td>{{end}}{{end}}</tr>{{end}}
</table></div></details>{{end}}
</section>{{end}}

{{with .Quantum}}<section id="quantum">
<div class="head"><h2>Quantum readiness</h2><span class="state {{$.QuantumState.Class}}"><svg class="ic"><use href="#i-{{$.QuantumState.Icon}}"/></svg>{{$.QuantumState.Label}}</span></div>
{{if .Reachable}}<div class="lead">{{ring .Score 132}}<div><h3>{{$.QuantumState.Headline}}</h3><p>{{$.QuantumState.Sub}}</p>
<div class="tally"><span class="good"><svg class="ic"><use href="#i-ok"/></svg>{{len $.QuantumOK}} passed</span><span class="{{if $.QuantumFailed}}bad{{else}}mut{{end}}"><svg class="ic"><use href="#i-error"/></svg>{{len $.QuantumFailed}} failed</span>{{if $.QuantumWarn}}<span class="mid"><svg class="ic"><use href="#i-warn"/></svg>{{plural (len $.QuantumWarn) "warning" "warnings"}}</span>{{end}}</div></div></div>
<hr class="rule">
{{with .Connection}}<div class="figs"><div><b>{{.Version}}</b><span>{{if .Browser}}Protocol a browser gets{{else}}Protocol (classical-only handshake: the browser-style one failed){{end}}</span></div><div><b class="{{if eq (qLevelClass $.Quantum.Level) "good"}}good{{end}}">{{.Group}}</b><span>{{if .Browser}}Key exchange a browser gets{{else}}Key exchange of the classical-only handshake{{end}}</span></div><div><b style="font-size:20px;line-height:40px;overflow-wrap:anywhere">{{.Cipher}}</b><span>Cipher</span></div></div>{{end}}
{{if .KeyExchange}}<p class="sub">Hybrid post-quantum groups, each tried on its own</p><ul class="list" style="columns:1;margin-top:8px">{{range .KeyExchange}}<li>{{if eq .Supported "yes"}}<svg class="ic"><use href="#i-ok"/></svg><span>{{.Name}}: accepted</span>{{else if eq .Supported "no"}}<svg class="ic" style="color:var(--bad)"><use href="#i-error"/></svg><span>{{.Name}}: refused</span>{{else}}<svg class="ic" style="color:var(--mid)"><use href="#i-warn"/></svg><span>{{.Name}}: no answer in time</span>{{end}}</li>{{end}}</ul>{{end}}
{{if $.QuantumFailed}}<hr class="rule"><div class="findings">{{template "qchecks" (qchecksArg $.QuantumFailed "bad")}}</div>{{end}}
{{if $.QuantumWarn}}<p class="sub">Warnings: worth fixing</p><div class="findings">{{template "qchecks" (qchecksArg $.QuantumWarn "mid")}}</div>{{end}}
{{if $.QuantumOK}}<details class="more"><summary>{{len $.QuantumOK}} passed checks<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="findings">{{template "qchecks" (qchecksArg $.QuantumOK "good")}}</div></details>{{end}}
{{if $.QuantumOther}}<details class="more"><summary>{{len $.QuantumOther}} for information<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="findings">{{template "qchecks" (qchecksArg $.QuantumOther "info")}}</div></details>{{end}}
{{with .Certificate}}<details class="more"><summary>Certificate chain{{if .P256CAs}}: P-256 CA key in it{{end}}<svg class="ic chev"><use href="#i-chev"/></svg></summary>
<div class="tablewrap"><table><tr><th>Certificate</th><th>Role</th><th>Key</th></tr>{{range .Chain}}<tr><td class="page">{{.Subject}}</td><td>{{.Role}}</td><td{{if and .P256 (ne .Role "server")}} class="bad"{{end}}>{{.PublicKey}}</td></tr>{{end}}</table></div>
<p class="foot">Issued by {{.Issuer}} · valid {{.NotBefore}} to {{.NotAfter}} · {{if .Trusted}}validates against the system's root store{{else}}did not validate against the system's root store{{end}}</p></details>{{end}}
{{else}}<p class="lead"><span class="bad">{{.Summary}}</span></p>{{end}}
{{with .Partners}}<details class="more" {{if .Findings}}open{{end}}><summary>Third-party hosts: {{if .Error}}not checked{{else}}{{plural .Total "found" "found"}}{{if .Findings}}, {{.Findings}} to raise{{end}}{{end}}<svg class="ic chev"><use href="#i-chev"/></svg></summary>
{{if .Error}}<p class="foot">{{.Error}}</p>{{else if not .Hosts}}<p class="foot">The page loads nothing from other organisations' hosts.</p>{{else}}<p class="foot">Visitors' browsers also connect to these hosts. They are run by someone else: ask them, or load the resource from a host that does post-quantum key exchange with a chain free of P-256 CA keys.</p>
<div class="tablewrap"><table><tr><th>Host</th><th>Loads</th><th>Key exchange</th><th>Post-quantum</th><th>P-256 CA</th></tr>{{range .Hosts}}<tr><td class="page mono">{{.Host}}</td><td class="mut">{{join .Kinds ", "}}</td><td>{{quickGroup .QuickResult}}</td><td{{if and .Reachable (not .PostQuantum)}} class="bad"{{end}}>{{yesNo .Reachable .PostQuantum}}</td><td{{if .P256Chain}} class="bad"{{end}}>{{yesNo .Reachable .P256Chain}}</td></tr>{{end}}</table></div>
{{if gt .Total (len .Hosts)}}<p class="foot">The first {{len .Hosts}} of {{.Total}} were checked.</p>{{end}}{{end}}</details>{{end}}
{{with .Subdomains}}<details class="more"><summary>Subdomains of {{.Domain}}: {{if .Error}}not checked{{else}}{{.PostQuantum}} of {{.Reachable}} answering do post-quantum key exchange{{end}}<svg class="ic chev"><use href="#i-chev"/></svg></summary>
{{if .Error}}<p class="foot">{{.Error}}</p>{{else}}<div class="tablewrap"><table><tr><th>Host</th><th>Key exchange</th><th>Post-quantum</th><th>P-256 CA</th></tr>{{range .Hosts}}<tr><td class="page mono">{{.Host}}</td><td>{{quickGroup .}}</td><td{{if and .Reachable (not .PostQuantum)}} class="bad"{{end}}>{{yesNo .Reachable .PostQuantum}}</td><td{{if .P256Chain}} class="bad"{{end}}>{{yesNo .Reachable .P256Chain}}</td></tr>{{end}}</table></div>
<p class="foot">{{.Total}} names in certificate transparency logs{{if gt .Total (len .Hosts)}}, the first {{len .Hosts}} checked{{end}}{{if .Incomplete}} · the survey ran out of time{{end}}.</p>{{end}}</details>{{end}}
<p class="foot">{{.Address}}{{if .IP}} ({{.IP}}){{end}} · each probe is a bare TLS handshake · rules of {{.RulesVersion}}. Score: TLS 1.3 15, hybrid key exchange 35, browsers get it 20, TLS 1.0/1.1 off 10, certificate chain 20.</p>
</section>{{end}}

{{with .Lighthouse}}<section id="lighthouse">
<div class="head"><h2>Lighthouse</h2><span class="state {{$.LHState.Class}}"><svg class="ic"><use href="#i-{{$.LHState.Icon}}"/></svg>{{$.LHState.Label}}</span></div>
<div class="rings">{{range .Summary.Categories}}<div>{{ring .Average 112}}<span>{{label .Category}}{{if ne .Min .Max}}<small>{{.Min}} to {{.Max}} across pages</small>{{end}}</span></div>{{end}}</div>
<hr class="rule">
<div class="figs"><div><b class="{{if not $.PagesAttention}}good{{end}}">{{len $.PagesFine}}/{{.Summary.Audited}}</b><span>Pages scoring 90 or above</span></div>
<div><b class="{{if $.PagesAttention}}bad{{end}}">{{len $.PagesAttention}}</b><span>Pages below 90 in a category</span></div>
<div><b>{{len .Summary.Suggested}}</b><span>Optional improvements</span></div></div>
{{if .Summary.Common}}<hr class="rule"><p class="sub" id="lh-failed">Failing audits, most widespread first</p><div class="findings">{{template "audits" (auditsArg (head .Summary.Common 5) .Summary.Audited "bad" "Failed")}}</div>{{with tail .Summary.Common 5}}<details class="more"><summary>{{plural (len .) "more failing audit" "more failing audits"}}<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="findings">{{template "audits" (auditsArg . $.Lighthouse.Summary.Audited "bad" "Failed")}}</div></details>{{end}}{{end}}
{{if $.PagesAttention}}<details class="more" {{if le (len $.PagesAttention) 12}}open{{end}}><summary>{{plural (len $.PagesAttention) "page requires" "pages require"}} attention<svg class="ic chev"><use href="#i-chev"/></svg></summary>{{template "pages" (pagesArg $.CatShort $.PagesAttention)}}</details>{{end}}
{{if .Summary.Suggested}}<details class="more"><summary>{{plural (len .Summary.Suggested) "optional improvement" "optional improvements"}}<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="findings">{{template "audits" (auditsArg .Summary.Suggested .Summary.Audited "info" "Optional")}}</div></details>{{end}}
{{if $.PagesFine}}<details class="more"><summary>{{plural (len $.PagesFine) "healthy page" "healthy pages"}}<svg class="ic chev"><use href="#i-chev"/></svg></summary>{{template "pages" (pagesArg $.CatShort $.PagesFine)}}</details>{{end}}
{{with adjustmentNote .Pages}}<p class="foot">{{.}}</p>{{end}}
<p class="foot">{{label .Summary.Preset}} audit · {{.Summary.Audited}} pages tested{{if .Summary.Failed}} · {{.Summary.Failed}} could not be tested{{end}}</p>
</section>{{end}}
<footer>Generated by golighthouse {{.Version}}</footer>
</main>
<script>
(function(){var links=[].slice.call(document.querySelectorAll('.bar a[href^="#"]'));if(!('IntersectionObserver' in window))return;
var io=new IntersectionObserver(function(es){es.forEach(function(e){if(e.isIntersecting){links.forEach(function(a){a.classList.toggle('on',a.getAttribute('href')==='#'+e.target.id)})}})},{rootMargin:'-20% 0px -70% 0px'});
[].forEach.call(document.querySelectorAll('main section[id]'),function(s){io.observe(s)});
function openTarget(){var t=location.hash&&document.getElementById(location.hash.slice(1));for(var p=t;p;p=p.parentElement){if(p.tagName==='DETAILS')p.open=true}if(t)t.scrollIntoView()}
window.addEventListener('hashchange',openTarget);openTarget()})();
</script>
</body></html>
{{define "issues"}}{{$a := .}}{{range .Issues}}<article class="finding {{$a.Class}}" id="issue-{{.ID}}"><svg class="ic"><use href="#i-{{if eq $a.Class "bad"}}error{{else if eq $a.Class "mid"}}warn{{else}}info{{end}}"/></svg><div>
<div class="ftop"><h4>{{.Title}}</h4><span class="pill">{{$a.Pill}}</span></div>
<p class="what">{{.Why}}</p>
<p class="fixit"><b>How to fix:</b> {{.Fix}}</p>
<div class="reach">{{if .Pages}}<div class="line {{if eq $a.Class "info"}}hue{{else}}{{$a.Class}}{{end}}"><i style="width:{{pct .Pages $a.Total}}%"></i></div>{{.Pages}} of {{plural $a.Total "page" "pages"}}{{if ne .Count .Pages}} · {{plural .Count "place" "places"}}{{end}}{{else}}Affects the whole site{{end}}</div>
<details class="tech"><summary>View where it happens<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="techbody"><ul>{{range .Items}}<li><a href="{{.URL}}">{{path .URL}}</a>{{if .Target}} links to <span class="mono">{{.Target}}</span>{{end}}{{if .Detail}}: {{.Detail}}{{end}}</li>{{end}}</ul>{{if gt .Count (len .Items)}}<p class="mut">The first {{len .Items}} of {{.Count}} are shown.</p>{{end}}<dl><dt>Check id</dt><dd class="mono">{{.ID}}</dd></dl></div></details>
</div></article>{{end}}{{end}}
{{define "checks"}}{{$a := .}}{{range .Checks}}<article class="finding {{$a.Class}}" id="check-{{.ID}}"><svg class="ic"><use href="#i-{{if eq $a.Class "bad"}}error{{else if eq $a.Class "good"}}ok{{else}}info{{end}}"/></svg><div>
<div class="ftop"><h4>{{.Name}}</h4><span class="pill">{{if eq (print .Status) "pass"}}Passed{{else if eq (print .Status) "fail"}}Failed{{if not .Scored}} · optional{{end}}{{else if eq (print .Status) "unableToCheck"}}Not run{{else}}Info{{end}}</span></div>
<p class="what">{{.Message}}</p>
{{if .Fix}}<p class="fixit"><b>How to fix:</b> {{.Fix}}</p>{{end}}
<details class="tech"><summary>View technical details<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="techbody"><dl>
{{with checkAbout .ID}}<dt>What this checks</dt><dd>{{.}}</dd>{{end}}
<dt>Evidence ({{plural (len .Evidence) "step" "steps"}}, {{.DurationMs}} ms)</dt><dd><ul>{{range .Evidence}}<li class="{{.Finding.Outcome}}"><b>{{.Label}}</b>{{if .Response}} ({{if .Response.Error}}{{.Response.Error}}{{else}}HTTP {{.Response.Status}}{{end}}){{end}}: {{.Finding.Summary}}</li>{{end}}</ul></dd>
{{if .Spec}}<dt>Reference</dt><dd><a href="{{.Spec}}">{{.Spec}}</a></dd>{{end}}
<dt>Category</dt><dd>{{.CategoryTitle}}</dd><dt>Check id</dt><dd class="mono">{{.ID}}</dd></dl></div></details>
</div></article>{{end}}{{end}}
{{define "qchecks"}}{{$a := .}}{{range .Checks}}<article class="finding {{$a.Class}}" id="qcheck-{{.ID}}"><svg class="ic"><use href="#i-{{if eq $a.Class "bad"}}error{{else if eq $a.Class "mid"}}warn{{else if eq $a.Class "good"}}ok{{else}}info{{end}}"/></svg><div>
<div class="ftop"><h4>{{.Title}}</h4><span class="pill">{{if eq (print .Status) "pass"}}Passed{{else if eq (print .Status) "fail"}}Failed{{else if eq (print .Status) "warn"}}Warning{{else if eq (print .Status) "future"}}Not yet possible{{else}}Info{{end}}{{if .Scored}} · {{.Points}}/{{.MaxPoints}}{{end}}</span></div>
<p class="what">{{.Summary}}{{if .Detail}} {{.Detail}}{{end}}</p>
{{with .FixGuide}}<p class="fixit"><b>How to fix:</b> {{.Intro}}</p>{{if .Options}}<details class="tech"><summary>Fix for your server<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="techbody"><dl>{{range .Options}}<dt>{{.Label}}</dt><dd><pre>{{.Text}}</pre></dd>{{end}}{{if .Outro}}<dt>Note</dt><dd>{{.Outro}}</dd>{{end}}</dl></div></details>{{else if .Outro}}<p class="what">{{.Outro}}</p>{{end}}{{end}}
</div></article>{{end}}{{end}}
{{define "audits"}}{{$a := .}}{{range .Audits}}<article class="finding {{$a.Class}}"><svg class="ic"><use href="#i-{{if eq $a.Class "bad"}}error{{else}}info{{end}}"/></svg><div>
<div class="ftop"><h4>{{.Title}}</h4><span class="pill">{{$a.Pill}}</span></div>
<div class="reach"><div class="line {{if eq $a.Class "info"}}hue{{else}}{{$a.Class}}{{end}}"><i style="width:{{pct .Pages $a.Total}}%"></i></div>{{.Pages}} of {{plural $a.Total "page" "pages"}} · {{label .Category}}</div>
<details class="tech"><summary>View technical details<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="techbody"><dl><dt>Example pages</dt><dd>{{range .Examples}}{{path .}}<br>{{end}}</dd><dt>Lighthouse audit id</dt><dd class="mono">{{.ID}}</dd></dl><p class="mut" style="margin-top:12px">The pages below list what Lighthouse found on each one.</p></div></details>
</div></article>{{end}}{{end}}
{{define "pages"}}<div class="tablewrap"><table><tr><th>Page</th>{{range .Cats}}<th class="num">{{.}}</th>{{end}}<th class="num"><abbr title="Largest Contentful Paint: time until the main content shows">LCP</abbr></th><th class="num"><abbr title="Total Blocking Time: how long the page could not respond">TBT</abbr></th><th class="num"><abbr title="Cumulative Layout Shift: how much the layout jumps while loading">CLS</abbr></th></tr>
{{$n := len .Cats}}{{range .Pages}}<tr><td class="page"><a href="{{.URL}}">{{.Path}}</a>{{if .Report}}<small><a class="mut" href="{{.Report}}">Full Lighthouse report</a></small>{{end}}{{range .Adjustments}}<small class="mut">{{label .Category}} {{.Score}} counting robots.txt agent directives as valid; Lighthouse shows {{.Lighthouse}}</small>{{end}}</td>
{{if .Error}}<td colspan="{{$n}}" class="bad">{{.Error}}</td><td></td><td></td><td></td>{{else}}
{{range .Cells}}<td class="num">{{if .Has}}<span class="chip {{scoreClass .Value}}">{{.Value}}</span>{{else}}–{{end}}</td>{{end}}
<td class="num">{{(index .Metrics "lcp").Display}}</td><td class="num">{{(index .Metrics "tbt").Display}}</td><td class="num">{{(index .Metrics "cls").Display}}</td>{{end}}</tr>
{{if or .Failed .Suggestions}}<tr class="detail"><td colspan="99"><details class="tech" style="margin-top:0"><summary>{{if .Failed}}{{plural (len .Failed) "failed audit" "failed audits"}}{{end}}{{if and .Failed .Suggestions}}, {{end}}{{if .Suggestions}}{{plural (len .Suggestions) "optional improvement" "optional improvements"}}{{end}}<svg class="ic chev"><use href="#i-chev"/></svg></summary><div class="techbody"><dl>
{{range .Failed}}<dt class="bad">Failed: {{.Title}}{{if .Display}} ({{.Display}}){{end}}</dt><dd>{{if .Findings}}<pre>{{range .Findings}}{{.}}
{{end}}</pre>{{end}}</dd>{{end}}
{{range .Suggestions}}<dt>Optional: {{.Title}}{{if .Display}} ({{.Display}}){{end}}</dt><dd>{{if .Findings}}<pre>{{range .Findings}}{{.}}
{{end}}</pre>{{end}}</dd>{{end}}</dl></div></details></td></tr>{{end}}{{end}}
</table></div>{{end}}
`
