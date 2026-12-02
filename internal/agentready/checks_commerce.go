package agentready

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"golighthouse/internal/httpx"
)

// x402Header decodes the PAYMENT-REQUIRED response header of x402 v2: a
// base64 JSON object listing the payment options in "accepts".
func x402Header(resp *httpx.Response) bool {
	h := resp.Header.Get("Payment-Required")
	if h == "" {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(h)
	if err != nil {
		if raw, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(h, "=")); err != nil {
			return false
		}
	}
	var m map[string]any
	return json.Unmarshal(raw, &m) == nil && len(arr(m, "accepts")) > 0
}

// x402Body reports x402 v1 requirements carried in the JSON body.
func x402Body(resp *httpx.Response) bool {
	var m map[string]any
	return json.Unmarshal(resp.Body, &m) == nil && m["x402Version"] != nil && len(arr(m, "accepts")) > 0
}

func checkX402(s *scan, r *Result) {
	paths := []string{"/api", "/api/v1", s.target.Path}
	bodyOnly := ""
	for _, path := range paths {
		resp := s.c.Get(s.ctx, s.origin+path, nil)
		if resp.Err != nil {
			r.fetched("GET "+path, resp, neutral, "%s: %s", path, httpx.ErrText(resp.Err))
			continue
		}
		if resp.Status != 402 {
			r.fetched("GET "+path, resp, neutral, "%s returned %d (not 402)", path, resp.Status)
			continue
		}
		if x402Header(resp) {
			r.fetched("GET "+path, resp, positive, "%s returned 402 with a PAYMENT-REQUIRED header listing payment options", path)
			r.detail("path", path)
			r.pass("detected", "x402 payment protocol detected at %s", path)
			return
		}
		if x402Body(resp) {
			if bodyOnly == "" {
				bodyOnly = path
			}
			r.fetched("GET "+path, resp, negative, "%s returned 402 with x402 v1 requirements in the JSON body, but no PAYMENT-REQUIRED header", path)
			continue
		}
		r.fetched("GET "+path, resp, neutral, "%s returned 402 but no valid x402 payment headers", path)
	}
	// The x402 Bazaar lists services registered with a facilitator. A
	// listing is someone else's claim about the site, so it is reported
	// but does not pass the check by itself.
	bazaar := s.opts.BazaarURL
	if bazaar == "" {
		bazaar = "https://api.cdp.coinbase.com/platform/v2/x402/discovery/resources?limit=500"
	}
	if bazaar == "-" {
		r.step("fetch", "GET Bazaar discovery API", neutral, "Bazaar lookup skipped")
	} else if resp := s.c.GetLimit(s.ctx, bazaar, nil, 16<<20); resp.OK() {
		listed := bazaarLists(resp.Body, s.host)
		r.detail("listedInBazaar", listed)
		if listed {
			r.step("fetch", "GET Bazaar discovery API", neutral, "%s has a resource listed in the x402 Bazaar, but did not answer 402 with payment requirements here", s.host)
		} else {
			r.step("fetch", "GET Bazaar discovery API", neutral, "%s is not among the first 500 Bazaar resources", s.host)
		}
	} else {
		r.step("fetch", "GET Bazaar discovery API", neutral, "Bazaar API not available: %s", resp.Describe())
	}
	if bodyOnly != "" {
		r.detail("v1BodyAt", bodyOnly)
		r.fail("headerMissing", "x402 requirements found only in the 402 body at %s; no PAYMENT-REQUIRED header, which x402 v2 clients and Cloudflare's scanner look for", bodyOnly)
		return
	}
	r.fail("notDetected", "x402 payment protocol not detected")
}

// bazaarLists reports whether any "resource" URL in a Bazaar listing is on
// this host.
func bazaarLists(body []byte, host string) bool {
	var v any
	if json.Unmarshal(body, &v) != nil {
		return false
	}
	var walk func(any) bool
	walk = func(n any) bool {
		switch t := n.(type) {
		case map[string]any:
			if res, ok := t["resource"].(string); ok {
				if u, err := url.Parse(res); err == nil && sameSite(u.Hostname(), host) {
					return true
				}
			}
			for _, c := range t {
				if walk(c) {
					return true
				}
			}
		case []any:
			for _, c := range t {
				if walk(c) {
					return true
				}
			}
		}
		return false
	}
	return walk(v)
}

// validPaymentInfo checks an x-payment-info extension: intent and method
// are required strings and amount must be declared (null means dynamic).
func validPaymentInfo(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	_, hasAmount := m["amount"]
	return (str(m, "intent") == "charge" || str(m, "intent") == "session") && str(m, "method") != "" && hasAmount
}

func checkMPP(s *scan, r *Result) {
	const path = "/openapi.json"
	resp := s.c.GetLimit(s.ctx, s.origin+path, nil, 16<<20)
	m, ok := jsonObject(resp)
	if !ok {
		r.fetched("GET "+path, resp, neutral, "%s", whyNotJSON(path, resp))
		r.fail("notDetected", "MPP payment discovery not detected")
		return
	}
	payable, malformed := 0, 0
	for _, item := range obj(m, "paths") {
		ops, _ := item.(map[string]any)
		for _, op := range ops {
			om, ok := op.(map[string]any)
			if !ok || om["x-payment-info"] == nil {
				continue
			}
			if validPaymentInfo(om["x-payment-info"]) {
				payable++
			} else {
				malformed++
			}
		}
	}
	r.detail("payableOperations", payable)
	r.detail("malformedPaymentInfo", malformed)
	if payable == 0 {
		if malformed > 0 {
			r.fetched("GET "+path, resp, negative, "%s has x-payment-info on %s, but none declares intent (charge or session), method and amount directly on the extension", path, plural(malformed, "operation", "operations"))
			r.fail("invalid", "MPP x-payment-info found on %s, but without intent, method and amount at its top level", plural(malformed, "operation", "operations"))
			return
		}
		r.fetched("GET "+path, resp, neutral, "%s found but no operations with x-payment-info", path)
		r.fail("notDetected", "MPP payment discovery not detected")
		return
	}
	r.detail("hasServiceInfo", m["x-service-info"] != nil)
	r.fetched("GET "+path, resp, positive, "%s declares x-payment-info on %s", path, plural(payable, "operation", "operations"))
	r.pass("detected", "MPP payment discovery found on %s", plural(payable, "operation", "operations"))
}

func checkUCP(s *scan, r *Result) {
	const path = "/.well-known/ucp"
	resp := s.get(path, nil)
	m, ok := jsonObject(resp)
	if !ok {
		r.fetched("GET "+path, resp, negative, "%s", whyNotJSON(path, resp))
		r.fail("notFound", "UCP profile not found")
		return
	}
	r.fetched("GET "+path, resp, positive, "Received JSON profile")
	profile := m
	if inner := obj(m, "ucp"); inner != nil {
		profile = inner
	}
	version := str(profile, "version")
	if version == "" {
		version = str(profile, "protocol_version")
	}
	if version == "" {
		r.step("validate", "Validate UCP profile structure", negative, "No ucp.version or protocol_version")
		r.fail("invalid", "UCP profile has no version")
		return
	}
	r.detail("version", version)
	r.detail("hasServices", profile["services"] != nil)
	r.detail("hasCapabilities", profile["capabilities"] != nil)
	r.step("validate", "Validate UCP profile structure", positive, "Has ucp.version %q", version)
	r.pass("found", "UCP profile exists")
}

func checkACP(s *scan, r *Result) {
	const path = "/.well-known/acp.json"
	resp := s.get(path, nil)
	m, ok := jsonObject(resp)
	if !ok {
		r.fetched("GET "+path, resp, negative, "%s", whyNotJSON(path, resp))
		r.fail("notFound", "ACP discovery document not found")
		return
	}
	r.fetched("GET "+path, resp, positive, "Received JSON document")
	proto := obj(m, "protocol")
	transports := strs(m, "transports")
	services := strs(obj(m, "capabilities"), "services")
	var issues []string
	if !strings.EqualFold(str(proto, "name"), "acp") {
		issues = append(issues, `protocol.name is not "acp"`)
	}
	if str(proto, "version") == "" {
		issues = append(issues, "protocol.version is missing")
	}
	if !isHTTPURL(str(m, "api_base_url")) {
		issues = append(issues, "api_base_url is not an absolute HTTP(S) URL")
	}
	if len(transports) == 0 {
		issues = append(issues, "transports is empty")
	}
	if len(services) == 0 {
		issues = append(issues, "capabilities.services is empty")
	}
	if len(issues) > 0 {
		r.step("validate", "Validate ACP discovery structure", negative, "%s", strings.Join(issues, "; "))
		r.fail("invalid", "ACP discovery document is invalid: %s", strings.Join(issues, "; "))
		return
	}
	r.detail("protocolVersion", str(proto, "version"))
	r.detail("supportedVersions", strs(proto, "supported_versions"))
	r.detail("apiBaseUrl", str(m, "api_base_url"))
	r.detail("transports", transports)
	r.detail("services", services)
	r.step("validate", "Validate ACP discovery structure", positive, "Found ACP protocol version %q with %d transport(s) and %d service(s)", str(proto, "version"), len(transports), len(services))
	r.pass("found", "ACP discovery document exists")
}

func checkAP2(s *scan, r *Result) {
	card, _ := s.agentCard()
	if card == nil {
		r.step("validate", "Check AP2 extension", negative, "No A2A Agent Card to declare AP2 in")
		r.fail("agentCardMissing", "AP2 not detected (no A2A Agent Card)")
		return
	}
	if uri := ap2Extension(card); uri != "" {
		r.detail("extension", uri)
		r.step("validate", "Check AP2 extension", positive, "A2A Agent Card declares the AP2 extension %s", uri)
		r.pass("declared", "AP2 declared in A2A Agent Card extensions")
		return
	}
	r.step("validate", "Check AP2 extension", negative, "A2A Agent Card found but no AP2 extension declared")
	r.fail("notDeclared", "AP2 not declared in A2A Agent Card extensions")
}

// paymentHosts are script/API hosts of payment SDKs. A page that loads one
// takes payments.
var paymentHosts = map[string]string{
	"js.stripe.com": "payment:stripe", "js.braintreegateway.com": "payment:braintree", "braintree-api.com": "payment:braintree",
	"paypal.com/sdk": "payment:paypal", "paypalobjects.com": "payment:paypal", "squarecdn.com": "payment:square",
	"checkoutshopper-live.adyen.com": "payment:adyen", "klarna.com": "payment:klarna", "afterpay.com": "payment:afterpay",
	"pay.google.com": "payment:google-pay", "apple-pay": "payment:apple-pay", "applepaysession": "payment:apple-pay",
	"cdn.shopify.com": "platform:shopify", "myshopify.com": "platform:shopify",
	"woocommerce": "platform:woocommerce", "bigcommerce.com": "platform:bigcommerce",
}

var (
	commercePaths = []string{"/cart", "/checkout", "/product", "/shop", "/store", "/collections", "/basket"}
	priceRe       = regexp.MustCompile(`[$€£]\s?\d{1,6}(?:[.,]\d{3})*[.,]\d{2}\b`)
	ldProductRe   = regexp.MustCompile(`"@type"\s*:\s*\[?\s*"(Product|Offer|AggregateOffer|Store|OnlineStore)"`)
)

// detectCommerce decides whether the site sells things, from structural
// signals on the target page. The commerce checks only count when it does.
func (s *scan) detectCommerce(rep *Report) (bool, []string) {
	signals := map[string]bool{}
	for _, id := range []string{"ucp", "acp", "x402", "mpp"} {
		if rep.passed(id) {
			signals["protocol:"+id] = true
		}
	}
	home := s.home()
	if home.OK() {
		lower := bytes.ToLower(home.Body)
		for host, name := range paymentHosts {
			if bytes.Contains(lower, []byte(host)) {
				signals[name] = true
			}
		}
		doc := s.homeDoc()
		for _, a := range doc.Anchors {
			u, err := s.target.Parse(a)
			if err != nil || !strings.EqualFold(u.Hostname(), s.target.Hostname()) {
				continue
			}
			for _, p := range commercePaths {
				if u.Path == p || strings.HasPrefix(u.Path, p+"/") || strings.HasPrefix(u.Path, p+"s/") || u.Path == p+"s" {
					signals["url:"+p] = true
				}
			}
		}
		for _, ld := range doc.JSONLD {
			if m := ldProductRe.FindStringSubmatch(ld); m != nil {
				signals["schema:"+m[1]] = true
			}
		}
		if doc.Meta["product:price:amount"] != "" || strings.HasPrefix(doc.Meta["og:type"], "product") {
			signals["meta:product"] = true
		}
		if len(priceRe.FindAll(home.Body, 3)) >= 3 {
			signals["prices:multiple"] = true
		}
	}
	list := make([]string, 0, len(signals))
	protocol := false
	for k := range signals {
		list = append(list, k)
		protocol = protocol || strings.HasPrefix(k, "protocol:")
	}
	sort.Strings(list)
	switch strings.ToLower(s.opts.Commerce) {
	case "yes", "true":
		return true, list
	case "no", "false":
		return false, list
	}
	return protocol || len(list) >= 2, list
}

// sameSite reports whether two hosts are the same site, ignoring www.
func sameSite(a, b string) bool {
	return strings.EqualFold(strings.TrimPrefix(a, "www."), strings.TrimPrefix(b, "www."))
}
