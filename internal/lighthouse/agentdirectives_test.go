package lighthouse

import (
	"strings"
	"testing"
)

// lhrWithRobots is a minimal Lighthouse report: an SEO category of two
// audits, weights 1 and 1, where robots-txt failed with the given items.
func lhrWithRobots(seo, items string) []byte {
	return []byte(`{"categories":{"seo":{"score":` + seo + `,"auditRefs":[{"id":"document-title","weight":1},{"id":"robots-txt","weight":1},{"id":"hreflang","weight":0}]}},
"audits":{"document-title":{"title":"Has a title","score":1,"scoreDisplayMode":"binary"},
"hreflang":{"title":"hreflang","score":1,"scoreDisplayMode":"binary"},
"robots-txt":{"title":"robots.txt is not valid","score":0,"scoreDisplayMode":"binary","details":{"type":"table","items":[` + items + `]}}}}`)
}

func parsed(t *testing.T, raw []byte) Page {
	t.Helper()
	var p Page
	if err := ParseReport(raw, &p); err != nil {
		t.Fatal(err)
	}
	AcceptAgentDirectives(raw, &p)
	return p
}

func TestAcceptAgentDirectives(t *testing.T) {
	p := parsed(t, lhrWithRobots("0.5", `{"index":"2","line":"Content-Signal: ai-train=no","message":"Unknown directive"},{"index":"7","line":"Agentmap: https://x/.well-known/ai-catalog.json","message":"Unknown directive"}`))
	if p.Scores["seo"] != 100 || len(p.Failed) != 0 || len(p.Adjustments) != 1 {
		t.Fatalf("%+v", p)
	}
	a := p.Adjustments[0]
	if a.Lighthouse != 50 || a.Score != 100 || !strings.Contains(a.Reason, "Content-Signal and Agentmap") {
		t.Errorf("%+v", a)
	}
}

func TestRealRobotsErrorsStillFail(t *testing.T) {
	for name, items := range map[string]string{
		"other unknown directive": `{"line":"Content-Signal: ai-train=no","message":"Unknown directive"},{"line":"Foo: bar","message":"Unknown directive"}`,
		"syntax error":            `{"line":"Content-Signal: ai-train=no","message":"Unknown directive"},{"line":"garbage","message":"Syntax not understood"}`,
		"rule outside a group":    `{"line":"Disallow: /x","message":"No user-agent specified"}`,
	} {
		p := parsed(t, lhrWithRobots("0.5", items))
		if p.Scores["seo"] != 50 || len(p.Failed) != 1 || p.Adjustments != nil {
			t.Errorf("%s: should not be adjusted: %+v", name, p)
		}
	}
}

// When the weights do not reproduce Lighthouse's own score, the score is
// left alone rather than guessed at.
func TestAcceptAgentDirectivesNeedsMatchingScore(t *testing.T) {
	p := parsed(t, lhrWithRobots("0.8", `{"line":"Agentmap: https://x/","message":"Unknown directive"}`))
	if p.Scores["seo"] != 80 || p.Adjustments != nil {
		t.Errorf("%+v", p)
	}
}

func TestRawScoresOption(t *testing.T) {
	raw := lhrWithRobots("0.5", `{"line":"Agentmap: https://x/","message":"Unknown directive"}`)
	var p Page
	if err := (&Options{RawScores: true}).parse(raw, &p); err != nil || p.Scores["seo"] != 50 {
		t.Errorf("%v %+v", err, p)
	}
	if err := (&Options{}).parse(raw, &p); err != nil || p.Scores["seo"] != 100 {
		t.Errorf("%v %+v", err, p)
	}
}
