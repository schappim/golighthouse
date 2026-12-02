// Package siteaudit is a technical SEO audit of a whole site: it fetches
// every page, checks its HTML, links, images and scripts, and reports
// issues as errors, warnings and notices. The list of issues follows
// Semrush's Site Audit, limited to what can be worked out from the site
// itself.
package siteaudit

// Severity ranks an issue.
type Severity string

const (
	Error   Severity = "error"
	Warning Severity = "warning"
	Notice  Severity = "notice"
)

// Thresholds used by the checks. They are this tool's own defaults.
const (
	titleMaxChars      = 70
	titleMinChars      = 10
	lowWordCount       = 200
	lowTextRatio       = 0.10
	hugeHTMLBytes      = 2 << 20
	slowPage           = 2000 // milliseconds to download the HTML
	maxOnPageLinks     = 3000
	maxURLParams       = 2
	longURL            = 200
	longLinkURL        = 2000
	maxClickDepth      = 3
	maxAssetFiles      = 100
	maxAssetBytes      = 2 << 20
	sitemapMaxBytes    = 50 << 20
	sitemapMaxURLs     = 50000
	certExpiringDays   = 30
	tooMuchContent     = 10000 // words
	outdatedAfterDays  = 365
	minSemanticElement = 2 // distinct kinds of semantic element
)

// Def describes one issue the audit knows about.
type Def struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Severity Severity `json:"severity"`
	Category string   `json:"category"`
	// Why is what the issue costs; Fix is what to change.
	Why string `json:"why,omitempty"`
	Fix string `json:"fix,omitempty"`
	// Unsupported is why golighthouse does not check this one.
	Unsupported string `json:"unsupported,omitempty"`
	// Needs names an option the check depends on.
	Needs string `json:"needs,omitempty"`
}

const (
	catCrawl    = "Crawlability"
	catOnPage   = "On-page SEO"
	catContent  = "Content"
	catTech     = "Technical SEO"
	catHTTPS    = "HTTPS"
	catIntl     = "International SEO"
	catAMP      = "AMP"
	catPerf     = "Performance"
	catLinks    = "Links"
	catAI       = "AI Search"
	needsGraph  = "the whole site (not available with --max-pages, --per-section, --include or --exclude)"
	needsExtern = "external link checks (off with --no-external)"
)

// Catalog lists every issue of Semrush's Site Audit, in its order, with
// the ones this tool cannot check marked as such.
var Catalog = []Def{
	// Errors
	{ID: "hreflangConflicts", Title: "Hreflang conflicts within page source code", Severity: Error, Category: catIntl,
		Why: "Conflicting hreflang annotations make search engines ignore them, so visitors can be sent to the wrong language version.",
		Fix: "Give each language-region code exactly one URL, include a self-referencing hreflang on every page, and make hreflang agree with rel=canonical (a page that canonicalises elsewhere should not carry hreflang)."},
	{ID: "status5xx", Title: "Pages returning 5XX status code", Severity: Error, Category: catCrawl,
		Why: "Server errors stop users and crawlers reaching the page, and repeated 5XX responses reduce how often a site is crawled.",
		Fix: "Read the server log for the failing URL, fix the error, and confirm the URL answers 200."},
	{ID: "titleMissing", Title: "Pages don't have title tags", Severity: Error, Category: catOnPage,
		Why: "The title is the main heading of a search result and a strong relevance signal.",
		Fix: "Add a unique, descriptive <title> inside <head>."},
	{ID: "titleDuplicate", Title: "Issues with duplicate title tags", Severity: Error, Category: catOnPage,
		Why: "Pages sharing a title compete with each other and give search engines no way to tell them apart.",
		Fix: "Write a distinct title for each page. If the pages really are the same, redirect or canonicalise them to one URL."},
	{ID: "contentDuplicate", Title: "Pages with duplicate content issues", Severity: Error, Category: catContent,
		Why: "Near-identical pages split ranking signals, and search engines pick one of them to show on their own.",
		Fix: "Merge the pages, or point the duplicates at the preferred one with rel=canonical or a 301 redirect. Otherwise give each page its own substantial content."},
	{ID: "linksBrokenInternal", Title: "Broken internal links", Severity: Error, Category: catLinks,
		Why: "Broken links send users and crawlers to dead ends and waste crawl budget.",
		Fix: "Update each link to a working URL, restore the missing page, or remove the link."},
	{ID: "crawlFailed", Title: "Pages couldn't be crawled", Severity: Error, Category: catCrawl,
		Why: "A page that times out or refuses the connection cannot be indexed.",
		Fix: "Check that the server answers this URL in reasonable time and is not blocking automated requests."},
	{ID: "crawlDNS", Title: "Pages couldn't be crawled (DNS resolution issues)", Severity: Error, Category: catCrawl,
		Why: "The hostname does not resolve, so nobody can reach the page.",
		Fix: "Fix the DNS record for the hostname, or correct the URL."},
	{ID: "crawlBadURL", Title: "Pages couldn't be crawled (incorrect URL formats)", Severity: Error, Category: catCrawl,
		Why: "A URL that is not valid cannot be requested.",
		Fix: "Correct the URL where it is listed (sitemap or page list)."},
	{ID: "imagesBrokenInternal", Title: "Broken internal images", Severity: Error, Category: catLinks,
		Why: "A missing image leaves a hole in the page and loses image search traffic.",
		Fix: "Restore the image file, correct its URL, or remove the <img>."},
	{ID: "descriptionDuplicate", Title: "Pages with duplicate meta descriptions", Severity: Error, Category: catOnPage,
		Why: "Identical descriptions make different pages look the same in search results.",
		Fix: "Write a distinct meta description for each page."},
	{ID: "robotsFormat", Title: "Format errors in Robots.txt file", Severity: Error, Category: catCrawl,
		Why: "Crawlers skip lines they cannot parse, so rules you rely on may not apply.",
		Fix: "Use one 'Field: value' pair per line, start each group with User-agent, and serve the file as text/plain."},
	{ID: "sitemapFormat", Title: "Format errors in sitemap.xml files", Severity: Error, Category: catCrawl,
		Why: "A sitemap that is not well-formed XML is ignored.",
		Fix: "Regenerate the sitemap as valid XML: a <urlset> of <url><loc> entries or a <sitemapindex>, with absolute URLs."},
	{ID: "sitemapIncorrectPages", Title: "Incorrect pages found in sitemap.xml", Severity: Error, Category: catCrawl,
		Why: "A sitemap should list only the canonical, indexable, 200-status URLs; anything else wastes crawl budget and muddles which URL should rank.",
		Fix: "Remove URLs that redirect, return an error, are noindex, or canonicalise to another URL; list the final URL instead."},
	{ID: "wwwResolve", Title: "Pages with a WWW resolve issue", Severity: Error, Category: catCrawl,
		Why: "When both the www and non-www hostnames serve the site, search engines see two copies of it.",
		Fix: "301-redirect one hostname to the other, and keep rel=canonical on the preferred one."},
	{ID: "viewportMissing", Title: "Pages with no viewport tag", Severity: Error, Category: catTech,
		Why: "Without a viewport meta tag, phones render the page at desktop width.",
		Fix: `Add <meta name="viewport" content="width=device-width, initial-scale=1"> to <head>.`},
	{ID: "htmlTooLarge", Title: "Size of HTML on a page is too large", Severity: Error, Category: catPerf,
		Why: "Very large HTML is slow to download and parse, and crawlers may cut it off.",
		Fix: "Move inline scripts, styles and data out of the HTML, and paginate very long lists."},
	{ID: "ampNoCanonical", Title: "AMP pages with no canonical tag", Severity: Error, Category: catAMP,
		Why: "An AMP page must point at its canonical version to be eligible for AMP features.",
		Fix: `Add <link rel="canonical"> pointing at the regular version of the page (or at itself if AMP is the only version).`},
	{ID: "hreflangInvalid", Title: "Issues with hreflang values", Severity: Error, Category: catIntl,
		Why: "An hreflang value that is not a valid language (and optional region) code is ignored.",
		Fix: "Use an ISO 639-1 language code, optionally followed by a hyphen and an ISO 3166-1 alpha-2 region, such as en or en-AU, or x-default."},
	{ID: "status4xx", Title: "Pages returning 4XX status code", Severity: Error, Category: catCrawl,
		Why: "The page is listed or linked but does not exist for users or crawlers.",
		Fix: "Restore the page, redirect its URL to the closest replacement, or remove it from the sitemap and from links."},
	{ID: "hreflangBrokenLinks", Title: "Issues with incorrect hreflang links", Severity: Error, Category: catIntl,
		Why: "Hreflang must point at absolute URLs that answer 200; anything else is ignored.",
		Fix: "Use absolute URLs in hreflang and point each at the final, working URL of that language version."},
	{ID: "nonSecurePages", Title: "Non-secure pages", Severity: Error, Category: catHTTPS,
		Why: "A page served over HTTP that asks for a password sends it unencrypted, and browsers warn about it.",
		Fix: "Serve the page over HTTPS and redirect its HTTP URL."},
	{ID: "certificateExpiring", Title: "Issues with expiring or expired certificate", Severity: Error, Category: catHTTPS,
		Why: "An expired certificate makes browsers block the site.",
		Fix: "Renew the certificate, and automate renewal."},
	{ID: "oldSecurityProtocol", Title: "Issues with old security protocol", Severity: Error, Category: catHTTPS,
		Why: "TLS 1.0 and 1.1 are deprecated and have known weaknesses.",
		Fix: "Disable TLS 1.0 and 1.1 on the server or CDN; allow TLS 1.2 and 1.3 only."},
	{ID: "certificateName", Title: "Issues with incorrect certificate name", Severity: Error, Category: catHTTPS,
		Why: "A certificate that does not cover the hostname makes browsers show a security error.",
		Fix: "Install a certificate whose subject alternative names include this hostname."},
	{ID: "mixedContent", Title: "Issues with mixed content", Severity: Error, Category: catHTTPS,
		Why: "HTTP resources on an HTTPS page are blocked or flagged by browsers.",
		Fix: "Load every script, stylesheet, image, frame and media file over HTTPS."},
	{ID: "noHTTPSRedirect", Title: "No redirect or canonical to HTTPS homepage from HTTP version", Severity: Error, Category: catHTTPS,
		Why: "If the HTTP homepage serves content of its own, the site exists twice and visitors can stay on the insecure copy.",
		Fix: "301-redirect http:// to https:// for the whole site."},
	{ID: "redirectChains", Title: "Redirect chains and loops", Severity: Error, Category: catCrawl,
		Why: "Each extra redirect slows the visit and leaks ranking signals; a loop never arrives.",
		Fix: "Point the link and the first redirect straight at the final URL."},
	{ID: "ampHTML", Title: "AMP HTML issues", Severity: Error, Category: catAMP, Unsupported: "needs the AMP validator"},
	{ID: "ampStyle", Title: "AMP style and layout issues", Severity: Error, Category: catAMP, Unsupported: "needs the AMP validator"},
	{ID: "ampTemplating", Title: "AMP templating issues", Severity: Error, Category: catAMP, Unsupported: "needs the AMP validator"},
	{ID: "canonicalBroken", Title: "Pages with a broken canonical link", Severity: Error, Category: catOnPage,
		Why: "A canonical that points at a missing page tells search engines to index nothing.",
		Fix: "Point rel=canonical at a URL that answers 200, normally the page itself."},
	{ID: "canonicalMultiple", Title: "Pages with multiple canonical URLs", Severity: Error, Category: catOnPage,
		Why: "With more than one rel=canonical, search engines ignore all of them.",
		Fix: "Keep exactly one <link rel=\"canonical\"> per page."},
	{ID: "metaRefresh", Title: "Pages with a meta refresh tag", Severity: Error, Category: catTech,
		Why: "Meta refresh redirects are slow, confuse users and pass signals poorly.",
		Fix: "Replace the meta refresh with a server-side 301 redirect."},
	{ID: "assetsBrokenInternal", Title: "Issues with broken internal JavaScript and CSS files", Severity: Error, Category: catTech,
		Why: "A missing script or stylesheet can break how the page looks and works, for users and for rendering crawlers.",
		Fix: "Restore the file or correct the URL in the page."},
	{ID: "weakCiphers", Title: "Subdomains don't support secure encryption algorithms", Severity: Error, Category: catHTTPS,
		Why: "A server that accepts weak cipher suites lets connections be downgraded to breakable encryption.",
		Fix: "Disable RC4, 3DES and other weak cipher suites on the server or CDN."},
	{ID: "sitemapTooLarge", Title: "Sitemap.xml files are too large", Severity: Error, Category: catCrawl,
		Why: "A sitemap over 50 MB or 50,000 URLs is not processed.",
		Fix: "Split the sitemap into several files listed in a sitemap index."},
	{ID: "slowPages", Title: "Pages with slow load speed", Severity: Error, Category: catPerf,
		Why: "Slow HTML delays everything else on the page and loses visitors.",
		Fix: "Reduce server response time: cache rendered pages, fix slow queries, and serve through a CDN. Lighthouse gives the full picture for these URLs."},
	{ID: "structuredDataInvalid", Title: "Invalid structured data items", Severity: Error, Category: catTech,
		Why: "Structured data that cannot be parsed earns no rich results.",
		Fix: "Make each JSON-LD block valid JSON with an @context and an @type. Validate the result with Google's Rich Results Test."},
	{ID: "linksMalformed", Title: "Malformed links", Severity: Error, Category: catLinks,
		Why: "A link whose URL is not valid cannot be followed.",
		Fix: "Correct the href: check the scheme (https://), stray spaces and missing slashes."},
	{ID: "viewportNoWidth", Title: "Missing the viewport width value", Severity: Error, Category: catTech,
		Why: "A viewport tag without a width does not make the page fit the screen.",
		Fix: `Use <meta name="viewport" content="width=device-width, initial-scale=1">.`},

	// Warnings
	{ID: "titleTooLong", Title: "Pages with too much text within the title tags", Severity: Warning, Category: catOnPage,
		Why: "Long titles are cut off in search results.",
		Fix: "Shorten the title to 70 characters or fewer, with the important words first."},
	{ID: "titleTooShort", Title: "Pages without enough text within the title tags", Severity: Warning, Category: catOnPage,
		Why: "A very short title says little about the page.",
		Fix: "Write a descriptive title of more than 10 characters."},
	{ID: "lowTextRatio", Title: "Pages with low text-HTML ratio", Severity: Warning, Category: catContent,
		Why: "Little text in a lot of markup can mean thin content or bloated HTML.",
		Fix: "Add useful text, or remove inline scripts, styles and unused markup."},
	{ID: "descriptionMissing", Title: "Pages without meta descriptions", Severity: Warning, Category: catOnPage,
		Why: "Without a description, search engines write the snippet themselves.",
		Fix: `Add <meta name="description" content="..."> summarising the page.`},
	{ID: "h1EqualsTitle", Title: "Pages with duplicate H1 and title tags", Severity: Warning, Category: catOnPage,
		Why: "An identical title and H1 misses the chance to use a second, complementary phrasing.",
		Fix: "Word the H1 for the reader on the page and the title for the search result."},
	{ID: "h1Missing", Title: "Pages without an h1 heading", Severity: Warning, Category: catOnPage,
		Why: "The H1 tells users and search engines what the page is about.",
		Fix: "Add one <h1> that states the page's topic."},
	{ID: "urlUnderscore", Title: "Pages with an underscore in the URL", Severity: Warning, Category: catOnPage,
		Why: "Search engines treat a hyphen as a word separator but not an underscore.",
		Fix: "Use hyphens in new URLs. Only rename existing URLs if you redirect the old ones."},
	{ID: "sitemapNotInRobots", Title: "Sitemap.xml not indicated in robots.txt", Severity: Warning, Category: catCrawl,
		Why: "A Sitemap line in robots.txt is how crawlers find the sitemap on their own.",
		Fix: "Add 'Sitemap: https://YOUR-SITE/sitemap.xml' to robots.txt."},
	{ID: "lowWordCount", Title: "Pages with a low word count", Severity: Warning, Category: catContent,
		Why: "Pages with very little text rarely answer a query well.",
		Fix: "Add content that covers the topic, merge the page into a fuller one, or mark it noindex if it is not meant to rank."},
	{ID: "redirectTemporary", Title: "Pages with temporary redirects", Severity: Warning, Category: catCrawl,
		Why: "A 302 or 307 tells search engines to keep the old URL indexed.",
		Fix: "Use a 301 or 308 if the move is permanent, and link straight to the destination."},
	{ID: "imagesNoAlt", Title: "Images without alt attributes", Severity: Warning, Category: catOnPage,
		Why: "Alt text describes an image to screen readers and to search engines.",
		Fix: `Add an alt attribute to every <img>: a short description, or alt="" for purely decorative images.`},
	{ID: "imagesBrokenExternal", Title: "Broken external images", Severity: Warning, Category: catLinks, Needs: needsExtern,
		Why: "An image hosted elsewhere has gone missing, leaving a hole in the page.",
		Fix: "Host the image yourself, point at a working URL, or remove it."},
	{ID: "urlTooManyParams", Title: "Pages with too many parameters in their URLs", Severity: Warning, Category: catOnPage,
		Why: "URLs with many parameters look uninviting and create near-duplicate pages.",
		Fix: "Use path segments for content and keep query parameters for filters that are not meant to be indexed."},
	{ID: "noLangOrHreflang", Title: "Pages with no hreflang and lang attributes", Severity: Warning, Category: catIntl,
		Why: "With neither a lang attribute nor hreflang, the page's language has to be guessed.",
		Fix: `Add lang to the <html> element, e.g. <html lang="en-AU">.`},
	{ID: "charsetMissing", Title: "Pages without character encoding declared", Severity: Warning, Category: catTech,
		Why: "Without a declared encoding, browsers may show garbled characters.",
		Fix: `Add <meta charset="utf-8"> at the top of <head>, or send charset=utf-8 in the Content-Type header.`},
	{ID: "doctypeMissing", Title: "Pages without doctype declared", Severity: Warning, Category: catTech,
		Why: "Without a doctype, browsers render the page in quirks mode.",
		Fix: "Start the document with <!DOCTYPE html>."},
	{ID: "pluginContent", Title: "Incompatible plugin content", Severity: Warning, Category: catTech,
		Why: "Flash, Java applets and other plugin content do not run on phones or in current browsers and cannot be indexed.",
		Fix: "Replace <object>, <embed> and <applet> content with HTML5."},
	{ID: "frames", Title: "Pages containing frames", Severity: Warning, Category: catTech,
		Why: "Content inside <frame> and <frameset> is not attributed to the page that shows it.",
		Fix: "Replace framesets with ordinary pages."},
	{ID: "linksBrokenExternal", Title: "Broken external links", Severity: Warning, Category: catLinks, Needs: needsExtern,
		Why: "Links to pages that no longer exist frustrate users and suggest the page is unmaintained.",
		Fix: "Update each link to a working URL or remove it."},
	{ID: "linksInternalNofollow", Title: "Internal links containing nofollow attribute", Severity: Warning, Category: catLinks,
		Why: "rel=nofollow on an internal link stops ranking signals flowing to your own page.",
		Fix: "Remove nofollow from internal links. Use robots.txt or noindex for pages that should stay out of search."},
	{ID: "tooManyLinks", Title: "Pages with too many on-page links", Severity: Warning, Category: catLinks,
		Why: "Thousands of links on one page dilute each link's value and crawlers may not follow them all.",
		Fix: "Reduce the number of links: paginate long lists and trim repeated navigation."},
	{ID: "sitemapMissing", Title: "Sitemap.xml not found", Severity: Warning, Category: catCrawl,
		Why: "A sitemap helps search engines find every page, especially on large or new sites.",
		Fix: "Publish an XML sitemap at /sitemap.xml and list it in robots.txt."},
	{ID: "noSNI", Title: "Subdomains don't support SNI", Severity: Warning, Category: catHTTPS, Unsupported: "cannot be told apart from outside the server; every current TLS stack supports SNI"},
	{ID: "homepageNoHTTPS", Title: "Homepage does not use HTTPS encryption", Severity: Warning, Category: catHTTPS,
		Why: "Browsers mark HTTP sites as not secure, and HTTPS is a ranking signal.",
		Fix: "Install a certificate and serve the site over HTTPS."},
	{ID: "sitemapHTTPUrls", Title: "HTTP URLs in sitemap.xml for HTTPS site", Severity: Warning, Category: catHTTPS,
		Why: "The sitemap should list the URLs you want indexed, and on an HTTPS site those are HTTPS.",
		Fix: "Regenerate the sitemap with https:// URLs."},
	{ID: "linksToHTTP", Title: "Links on HTTPS pages leading to HTTP page", Severity: Warning, Category: catHTTPS,
		Why: "A link from a secure page to an HTTP page takes the visitor to an insecure one, usually through an extra redirect.",
		Fix: "Change the links to https://."},
	{ID: "uncompressedPages", Title: "Uncompressed pages", Severity: Warning, Category: catPerf,
		Why: "HTML sent without compression is several times larger than it needs to be.",
		Fix: "Turn on gzip or Brotli for text/html on the server or CDN."},
	{ID: "resourcesBlockedInternal", Title: "Issues with blocked internal resources in robots.txt", Severity: Warning, Category: catCrawl,
		Why: "If crawlers cannot fetch your scripts, stylesheets and images, they cannot render the page as users see it.",
		Fix: "Remove the Disallow rule that covers these files, or add an Allow rule for them."},
	{ID: "assetsUncompressed", Title: "Issues with uncompressed JavaScript and CSS files", Severity: Warning, Category: catPerf,
		Why: "Scripts and stylesheets compress very well; sending them raw slows every page.",
		Fix: "Turn on gzip or Brotli for JavaScript and CSS."},
	{ID: "assetsUncached", Title: "Issues with uncached JavaScript and CSS files", Severity: Warning, Category: catPerf,
		Why: "Without caching headers, returning visitors download the same files again.",
		Fix: "Serve fingerprinted assets with Cache-Control: public, max-age=31536000, immutable."},
	{ID: "assetsTooLarge", Title: "Pages have a JavaScript and CSS total size that is too large", Severity: Warning, Category: catPerf,
		Why: "Megabytes of script and style delay rendering and interaction, most of all on phones.",
		Fix: "Remove unused code, split bundles so each page loads only what it needs, and defer the rest."},
	{ID: "assetsTooMany", Title: "Pages use too many JavaScript and CSS files", Severity: Warning, Category: catPerf,
		Why: "Each file is another request competing for the connection.",
		Fix: "Bundle files and remove scripts the page does not use."},
	{ID: "assetsUnminified", Title: "Issues with unminified JavaScript and CSS files", Severity: Warning, Category: catPerf,
		Why: "Whitespace and comments in production files are wasted bytes.",
		Fix: "Minify JavaScript and CSS in the build."},
	{ID: "linkURLTooLong", Title: "Too long link URLs", Severity: Warning, Category: catLinks,
		Why: "URLs over 2,000 characters can be cut off by browsers, servers and crawlers.",
		Fix: "Shorten the URL: move state out of the query string."},

	// Notices
	{ID: "llmsTxtMissing", Title: "Llms.txt not found", Severity: Notice, Category: catAI,
		Why: "llms.txt gives language models a short Markdown map of the site.",
		Fix: "Publish /llms.txt: an H1 with the site name, a short summary, then sections of links to the pages that matter."},
	{ID: "llmsTxtFormat", Title: "Llms.txt file has formatting issues", Severity: Notice, Category: catAI,
		Why: "Tools that read llms.txt expect the proposed structure.",
		Fix: "Start the file with one '# Name' heading, optionally a '> summary' blockquote, then '## Section' headings with lists of '- [Title](URL): note' links."},
	{ID: "tooMuchContent", Title: "Too much content", Severity: Notice, Category: catAI,
		Why: "Very long pages can be cut off when an AI model reads them, so the end may never be seen.",
		Fix: "Put the key facts first, and split very long pages into focused ones."},
	{ID: "outdatedContent", Title: "Outdated Content", Severity: Notice, Category: catAI,
		Why: "An old Last-Modified date tells AI search and crawlers the content may be stale.",
		Fix: "Review and update the page, and make sure Last-Modified reflects real changes."},
	{ID: "lowSemanticHTML", Title: "Low Semantic HTML Usage", Severity: Notice, Category: catAI,
		Why: "Elements such as <main>, <article>, <nav> and <header> tell machines which part of the page is the content.",
		Fix: "Wrap the main content in <main> (and <article> where it stands alone), and use <header>, <nav>, <section> and <footer> instead of generic <div>s."},
	{ID: "contentNotOptimized", Title: "Content not optimized", Severity: Notice, Category: catAI, Unsupported: "a judgement about meaning, not something to measure from markup; ask a language model to review the page"},
	{ID: "oneIncomingLink", Title: "Pages with only one incoming internal link", Severity: Notice, Category: catLinks, Needs: needsGraph,
		Why: "A page linked from only one place is hard to find and receives little internal authority.",
		Fix: "Link to the page from other relevant pages."},
	{ID: "resourcesAsLinks", Title: "Resources formatted as page link", Severity: Notice, Category: catLinks,
		Why: "A link straight to an image or other file takes the visitor off the page and gives crawlers nothing to index.",
		Fix: "Link to a page that presents the file, or leave it if a direct download is intended."},
	{ID: "external403", Title: "Links to external pages or resources returned a 403 HTTP status code", Severity: Notice, Category: catLinks, Needs: needsExtern,
		Why: "The other site refused the automated request. The link usually works in a browser, so this is for information.",
		Fix: "Open the link in a browser; replace it only if it is really broken."},
	{ID: "nonDescriptiveAnchors", Title: "Links with non-descriptive anchor text", Severity: Notice, Category: catLinks,
		Unsupported: "covered by Lighthouse: the link-text audit in its SEO category (golighthouse lighthouse)"},
	{ID: "deepPages", Title: "Pages that need more than 3 clicks to be reached", Severity: Notice, Category: catLinks, Needs: needsGraph,
		Why: "Pages far from the homepage are crawled less often and seen as less important.",
		Fix: "Link to them from hub pages, or flatten the navigation."},
	{ID: "externalNofollow", Title: "Outgoing external links containing no follow attributes", Severity: Notice, Category: catLinks,
		Why: "For information: nofollow is right for paid or untrusted links, and unnecessary for sources you vouch for.",
		Fix: "Keep nofollow or sponsored on paid and user-submitted links; remove it from the rest."},
	{ID: "noHSTS", Title: "Subdomains don't support HSTS", Severity: Notice, Category: catHTTPS,
		Why: "Without HSTS, a browser can be made to load the site over HTTP first.",
		Fix: "Send Strict-Transport-Security: max-age=31536000; includeSubDomains on HTTPS responses."},
	{ID: "urlTooLong", Title: "URLs longer than 200 characters", Severity: Notice, Category: catOnPage,
		Why: "Long URLs are hard to read and share.",
		Fix: "Use shorter paths for new pages."},
	{ID: "h1Multiple", Title: "Pages with more than one H1 tag", Severity: Notice, Category: catOnPage,
		Why: "Several H1s blur what the page's main topic is.",
		Fix: "Keep one <h1> and use <h2> to <h6> for the sections under it."},
	{ID: "robotsMissing", Title: "Robots.txt not found", Severity: Notice, Category: catCrawl,
		Why: "robots.txt tells crawlers what they may fetch and where the sitemap is.",
		Fix: "Serve /robots.txt as text/plain with at least a User-agent group and a Sitemap line."},
	{ID: "hreflangLangMismatch", Title: "Pages with hreflang language mismatch issues", Severity: Notice, Category: catIntl,
		Why: "The page's own hreflang says one language and its lang attribute says another.",
		Fix: "Make the self-referencing hreflang and the <html lang> attribute name the same language."},
	{ID: "blockedFromCrawling", Title: "Pages that were blocked from crawling", Severity: Notice, Category: catCrawl,
		Why: "Pages disallowed in robots.txt or marked noindex stay out of search results. Fine when intended.",
		Fix: "If the page should rank, remove the Disallow rule or the noindex. If not, take it out of the sitemap."},
	{ID: "orphanedAnalytics", Title: "Orphaned pages (from Google Analytics)", Severity: Notice, Category: catLinks, Unsupported: "needs Google Analytics data"},
	{ID: "orphanedSitemap", Title: "Orphaned pages (in sitemap)", Severity: Notice, Category: catLinks, Needs: needsGraph,
		Why: "A page in the sitemap that no other page links to is hard for users to find and gets no internal authority.",
		Fix: "Link to the page from relevant pages, or remove it from the sitemap if it is not needed."},
	{ID: "xRobotsNoindex", Title: "Pages blocked by X-Robots-Tag: noindex HTTP header", Severity: Notice, Category: catCrawl,
		Why: "The header keeps the page out of search results. Fine when intended.",
		Fix: "Remove the X-Robots-Tag header if the page should be indexed."},
	{ID: "resourcesBlockedExternal", Title: "Issues with blocked external resources in robots.txt", Severity: Notice, Category: catCrawl, Needs: needsExtern,
		Why: "A third party's robots.txt stops crawlers fetching a file your page needs to render.",
		Fix: "If the file matters for rendering, host it yourself or use a provider that allows crawling."},
	{ID: "assetsBrokenExternal", Title: "Issues with broken external JavaScript and CSS files", Severity: Notice, Category: catTech, Needs: needsExtern,
		Why: "A third-party script or stylesheet no longer loads.",
		Fix: "Update the URL, host the file yourself, or remove the tag."},
	{ID: "redirectPermanent", Title: "URLs with a permanent redirect", Severity: Notice, Category: catCrawl,
		Why: "Links to redirected URLs work, but each costs an extra request.",
		Fix: "Link straight to the destination URL."},
	{ID: "linksNoAnchor", Title: "Links with no anchor text", Severity: Notice, Category: catLinks,
		Why: "A link with no text, image alt or label tells users and crawlers nothing about its target.",
		Fix: "Give the link visible text, an image with alt text, or an aria-label."},
}

var byID = func() map[string]*Def {
	m := map[string]*Def{}
	for i := range Catalog {
		m[Catalog[i].ID] = &Catalog[i]
	}
	return m
}()

// Find returns the definition of an issue id, or nil.
func Find(id string) *Def { return byID[id] }
