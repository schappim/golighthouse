// Package htmlx pulls the few things a scan needs out of an HTML page:
// meta tags, <link> elements, anchors, script sources and JSON-LD blocks.
package htmlx

import (
	"bytes"
	"strings"

	"golang.org/x/net/html"
)

// Link is a <link> element.
type Link struct {
	Rel  string
	Href string
	Type string
}

// Form is a <form> that declares itself as a WebMCP tool.
type Form struct {
	ToolName        string
	ToolDescription string
}

// Doc is what Parse extracts.
type Doc struct {
	Title   string
	Meta    map[string]string // name or property (lower-cased) -> content
	Links   []Link
	Anchors []string
	Scripts []string
	JSONLD  []string
	Forms   []Form
	Base    string
	Robots  string // content of <meta name="robots">
}

// Parse reads an HTML document. It never fails: broken markup yields
// whatever could be read.
func Parse(body []byte) *Doc {
	d := &Doc{Meta: map[string]string{}}
	z := html.NewTokenizer(bytes.NewReader(body))
	var inTitle, inLD bool
	var ld strings.Builder
	for {
		switch z.Next() {
		case html.ErrorToken:
			return d
		case html.TextToken:
			if inTitle {
				d.Title += string(z.Text())
			}
			if inLD {
				ld.Write(z.Text())
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "title":
				inTitle = false
				d.Title = strings.TrimSpace(d.Title)
			case "script":
				if inLD {
					d.JSONLD = append(d.JSONLD, ld.String())
					ld.Reset()
					inLD = false
				}
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			attrs := map[string]string{}
			for hasAttr {
				var k, v []byte
				k, v, hasAttr = z.TagAttr()
				attrs[strings.ToLower(string(k))] = string(v)
			}
			switch string(name) {
			case "title":
				inTitle = d.Title == ""
			case "base":
				if d.Base == "" {
					d.Base = attrs["href"]
				}
			case "meta":
				key := strings.ToLower(attrs["name"])
				if key == "" {
					key = strings.ToLower(attrs["property"])
				}
				if key != "" {
					if _, seen := d.Meta[key]; !seen {
						d.Meta[key] = attrs["content"]
					}
				}
			case "link":
				if attrs["href"] != "" {
					d.Links = append(d.Links, Link{Rel: strings.ToLower(attrs["rel"]), Href: attrs["href"], Type: strings.ToLower(attrs["type"])})
				}
			case "a":
				if h := strings.TrimSpace(attrs["href"]); h != "" {
					d.Anchors = append(d.Anchors, h)
				}
			case "form":
				if attrs["toolname"] != "" {
					d.Forms = append(d.Forms, Form{ToolName: attrs["toolname"], ToolDescription: attrs["tooldescription"]})
				}
			case "script":
				if src := attrs["src"]; src != "" {
					d.Scripts = append(d.Scripts, src)
				}
				if strings.EqualFold(strings.TrimSpace(attrs["type"]), "application/ld+json") {
					inLD = true
				}
			}
		}
	}
}

// LinksWithRel returns the <link> elements whose rel list contains rel.
func (d *Doc) LinksWithRel(rel string) []Link {
	var out []Link
	for _, l := range d.Links {
		for _, r := range strings.Fields(l.Rel) {
			if r == rel {
				out = append(out, l)
				break
			}
		}
	}
	return out
}
