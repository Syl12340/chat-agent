// Package webtools provides opt-in, bounded HTTPS tools with pinned public DNS.
package webtools

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type Config struct {
	Enabled      bool
	AllowedHosts []string
	// SearchURL is one or more public search engine results pages (HTML), for
	// example https://cn.bing.com/search . Several may be listed, separated by
	// commas or whitespace: they are the authorized sources a search may fall back
	// to, in order. They are read and parsed directly; no wrapper sits in between.
	SearchURL string
}
type Resolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

// maxSources bounds how many configured result pages one search may walk. A long
// list would turn one query into a burst of requests against sites that did not ask
// for it.
const maxSources = 3

// maxRedirects bounds one request's redirect chain. Together with the client's
// overall timeout this bounds both the number of hops and the wall-clock time a
// chain may consume.
const maxRedirects = 5

// pageLimit is how much of one response body is read. Anything beyond it is cut and
// reported as truncated rather than silently treated as the whole page.
const pageLimit = 256 << 10

// searchPageLimit is the same bound for a results page.
const searchPageLimit = pageLimit

type Client struct {
	hosts map[string]bool
	// searchURL keeps the first configured endpoint for callers that ask for one.
	searchURL string
	// sources are the configured result pages, in order of preference.
	sources  []*url.URL
	http     *http.Client
	resolver Resolver
	pages    ObservationStore
}

// Observations is shared by the page tools attached to this client's exit.
func (c *Client) Observations() *ObservationStore { return &c.pages }

var domain = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$`)
var deny = []netip.Prefix{}

func init() {
	for _, p := range []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4", "2001::/23", "2001:db8::/32", "2002::/16"} {
		deny = append(deny, netip.MustParsePrefix(p))
	}
}
func public(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() {
		return false
	}
	if addr.Is6() && !netip.MustParsePrefix("2000::/3").Contains(addr) {
		return false
	}
	for _, prefix := range deny {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}
func hostName(value string) bool {
	return len(value) <= 253 && domain.MatchString(value) && strings.Contains(value, ".") && !strings.Contains(value, "..") && net.ParseIP(value) == nil
}

// parseURL accepts one page address. A fragment is deliberately not refused: "#part"
// is a position inside a document, not a network destination, so rejecting the whole
// request because a link carried one made ordinary pages unreachable. The fragment is
// stripped before the request and kept as a locator where it is useful.
func parseURL(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return nil, failure(StagePolicy, CodeInvalidURL, "only HTTPS port 443 URLs without credentials are allowed")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !hostName(host) {
		return nil, failure(StagePolicy, CodeInvalidURL, "a valid DNS hostname is required, not an address or a bare name")
	}
	u.Host = host
	return u, nil
}

// withoutFragment returns the same address as a network target, and the fragment it
// carried as a page-internal locator.
func withoutFragment(u *url.URL) string {
	fragment := u.Fragment
	u.Fragment, u.RawFragment = "", ""
	return fragment
}

func New(c Config) (*Client, error) {
	if !c.Enabled {
		return nil, nil
	}
	client := &Client{hosts: map[string]bool{}, resolver: net.DefaultResolver}
	for _, value := range c.AllowedHosts {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
		if host == "" {
			continue
		}
		if !hostName(host) {
			return nil, errors.New("web allowlist must contain exact DNS names")
		}
		client.hosts[host] = true
	}
	for _, value := range splitSources(c.SearchURL) {
		u, err := parseURL(value)
		if err != nil || u.RawQuery != "" || u.Fragment != "" {
			// A configured result page is an address to request, so a query string or
			// a fragment in it is a configuration mistake rather than something to
			// silently drop: the engine builds the request itself.
			return nil, errors.New("search engine must be a plain HTTPS results-page URL")
		}
		client.sources = append(client.sources, u)
		if len(client.sources) == maxSources {
			break
		}
	}
	if len(client.sources) > 0 {
		client.searchURL = client.sources[0].String()
	}
	if len(client.hosts) == 0 && len(client.sources) == 0 {
		return nil, errors.New("enabled web tools require a search engine or allowed hosts")
	}
	client.http = client.publicHTTP()
	return client, nil
}

// splitSources reads the configured result pages. Commas and whitespace both
// separate entries, so an operator can list a second authorized source without a
// code change while a single URL stays exactly what it was.
func splitSources(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
	out := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" || seen[field] {
			continue
		}
		seen[field] = true
		out = append(out, field)
	}
	return out
}

// errRedirectBlocked is the sentinel a non-following client returns. It is kept for
// the shared helper below, whose callers were built around one fixed address.
var errRedirectBlocked = errors.New("redirects are not followed by this client")

// NewPublicHTTPClient shares the public-DNS/HTTPS boundary with local search's
// fixed upstream. It deliberately keeps the historical contract of one fixed address:
// its callers (channel file downloads, the local search upstream) were designed around
// that, and silently teaching someone else's client to follow redirects is not this
// package's change to make. The webtools client itself follows bounded public
// redirects, which is what a page read needs.
func NewPublicHTTPClient() *http.Client {
	client := &Client{resolver: net.DefaultResolver}
	out := client.publicHTTP()
	out.CheckRedirect = func(*http.Request, []*http.Request) error { return errRedirectBlocked }
	return out
}

func (client *Client) publicHTTP() *http.Client {
	transport := &http.Transport{Proxy: nil, DialContext: client.dial, TLSHandshakeTimeout: 4 * time.Second, ResponseHeaderTimeout: 5 * time.Second, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 4, MaxConnsPerHost: 2, MaxResponseHeaderBytes: 16 << 10}
	// The client timeout bounds a whole chain, redirects included; the per-hop
	// handshake and header timeouts bound one hop. Neither is a suggestion: a site
	// that stalls stops the request instead of holding the turn open.
	return &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: client.checkRedirect}
}

// requestPolicy is what one request is allowed to reach. It travels in the context so
// the redirect policy can apply the same rule to every hop that applied to the first.
type requestPolicy struct {
	// allowlist says the fetch allowlist governs this request's destinations. It is
	// false for a search request: where an engine's own results page redirects is
	// transport, while the allowlist answers "which pages may the model read".
	allowlist bool
	// hops records the redirect chain, so an observation can say where it ended up.
	hops *[]string
}

type policyKey struct{}

func withRequestPolicy(ctx context.Context, policy *requestPolicy) context.Context {
	return context.WithValue(ctx, policyKey{}, policy)
}

func policyFrom(ctx context.Context) *requestPolicy {
	if value, ok := ctx.Value(policyKey{}).(*requestPolicy); ok {
		return value
	}
	return &requestPolicy{allowlist: true}
}

// checkRedirect is the per-hop boundary: every redirect is a new destination and is
// checked as one. The dialer then re-resolves that hop's host and refuses private or
// reserved addresses, so a public name that moves to an internal address is caught
// even when the first site was fine.
func (client *Client) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return &Failure{Stage: StagePolicy, Code: CodeRedirectBlocked, Message: "the page redirected more than 5 times, which is treated as a loop", Host: req.URL.Hostname()}
	}
	target, err := parseURL(req.URL.String())
	if err != nil {
		// Redirecting away from HTTPS is not a navigation this tool follows: the
		// policy that makes every other request HTTPS-only would otherwise be one
		// Location header away from being optional.
		return &Failure{Stage: StagePolicy, Code: CodeRedirectBlocked, Message: "the page redirects to an address this tool does not follow (only public HTTPS on port 443)", Host: req.URL.Hostname()}
	}
	policy := policyFrom(req.Context())
	if policy.allowlist && len(client.hosts) > 0 && !client.hosts[target.Hostname()] {
		return &Failure{Stage: StagePolicy, Code: CodeRedirectBlocked, Message: "the page redirects to a host outside the fetch allowlist", Host: target.Hostname()}
	}
	// A fragment on a redirect target is a position in the next document: it is not a
	// destination and must not be sent as one.
	req.URL.Fragment, req.URL.RawFragment = "", ""
	// A redirect to another site must not carry the previous site's credentials.
	// net/http already drops the well-known ones, and this makes that explicit
	// instead of depending on it.
	previous := via[len(via)-1]
	if !sameSite(previous.URL.Hostname(), target.Hostname()) {
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
		req.Header.Del("Proxy-Authorization")
	}
	req.Host = ""
	if policy.hops != nil {
		*policy.hops = append(*policy.hops, target.Hostname()+target.EscapedPath())
	}
	return nil
}

// sameSite reports two hosts that are the same site for credential purposes.
func sameSite(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	if a == b {
		return true
	}
	return strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}

func (c *Client) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, failure(StagePolicy, CodePolicyDenied, "only port 443 is reachable")
	}
	addresses, err := c.resolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 || len(addresses) > 16 {
		return nil, &Failure{Stage: StageTransport, Code: CodeDNSFailed, Message: "the host name did not resolve", Retryable: true, Host: host}
	}
	for _, address := range addresses {
		if !public(address.IP) {
			return nil, &Failure{Stage: StagePolicy, Code: CodePrivateDestination, Message: "the host resolves to a private or reserved address, which is never fetched", Host: host}
		}
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	for _, address := range addresses {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(address.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
	}
	return nil, &Failure{Stage: StageTransport, Code: CodeConnectTimeout, Message: "could not open a connection to the site", Retryable: true, Host: host}
}
func (c *Client) FetchEnabled() bool  { return c != nil && (len(c.hosts) > 0 || len(c.sources) > 0) }
func (c *Client) SearchEnabled() bool { return c != nil && len(c.sources) > 0 }

// sourceHosts names the configured search sources, in order.
func (c *Client) sourceHosts() []string {
	if c == nil {
		return nil
	}
	out := make([]string, 0, len(c.sources))
	for _, source := range c.sources {
		out = append(out, source.Hostname())
	}
	return out
}

// response is one completed request: the bytes, what kind they are, and where they
// actually came from once redirects were followed.
type response struct {
	Body      []byte
	Kind      string
	Truncated bool
	// FinalURL is the address the body was served from, after the redirect chain.
	FinalURL *url.URL
	// Hops records each redirect destination, as host and path.
	Hops []string
}

func (r response) finalURL() *url.URL { return r.FinalURL }

// requestSpec is what one request is: who it claims to be, how much is read, what it
// says it accepts, and which boundary applies.
type requestSpec struct {
	agent  string
	key    string
	limit  int64
	accept string
	policy *requestPolicy
}

// get performs one bounded GET. Every request — page, search or download — goes
// through this path so the boundary cannot be avoided by choosing a different tool.
func (c *Client) get(ctx context.Context, u *url.URL, spec requestSpec) (response, error) {
	out := response{}
	policy := spec.policy
	if policy == nil {
		policy = &requestPolicy{allowlist: true}
	}
	if policy.hops == nil {
		policy.hops = &out.Hops
	}
	ctx = withRequestPolicy(ctx, policy)
	if spec.agent == "" {
		spec.agent = "ChatAgent/0.3"
	}
	if spec.accept == "" {
		spec.accept = "text/plain, text/html, application/json"
	}
	if spec.limit <= 0 {
		spec.limit = pageLimit
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return out, failure(StagePolicy, CodeInvalidURL, "the address is not a valid request target")
	}
	req.Header.Set("User-Agent", spec.agent)
	req.Header.Set("Accept", spec.accept)
	if spec.agent == browserAgent {
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	}
	if spec.key != "" {
		req.Header.Set("Authorization", "Bearer "+spec.key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return out, context.Cause(ctx)
		}
		return out, transportFailure(err, u.Hostname())
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return out, statusFailure(resp, u.Hostname(), time.Now())
	}
	if resp.Request != nil && resp.Request.URL != nil {
		final := *resp.Request.URL
		out.FinalURL = &final
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, spec.limit+1))
	if err != nil {
		return out, &Failure{Stage: StageTransport, Code: CodeConnectTimeout, Message: "the connection broke while reading the page", Retryable: true, Host: u.Hostname()}
	}
	out.Truncated = int64(len(data)) > spec.limit
	if out.Truncated {
		data = data[:spec.limit]
	}
	out.Body = data
	out.Kind = strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	return out, nil
}

// transportFailure names what went wrong before any bytes arrived. The dialer
// already classifies DNS and destination problems, so those are passed through;
// what is left is a boundary refusal, a TLS problem, or a timeout.
func transportFailure(err error, host string) *Failure {
	var named *Failure
	if errors.As(err, &named) {
		return named
	}
	if errors.Is(err, errRedirectBlocked) {
		return &Failure{Stage: StagePolicy, Code: CodeRedirectBlocked, Message: "the site redirects elsewhere, and this client does not follow redirects; open the final address instead", Host: host}
	}
	var netErr net.Error
	timeout := errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())
	var recordErr tls.RecordHeaderError
	var authorityErr x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var certificateErr x509.CertificateInvalidError
	if errors.As(err, &recordErr) || errors.As(err, &authorityErr) || errors.As(err, &hostnameErr) || errors.As(err, &certificateErr) {
		return &Failure{Stage: StageTransport, Code: CodeTLSFailed, Message: "the site's certificate could not be verified", Host: host}
	}
	if timeout {
		return &Failure{Stage: StageTransport, Code: CodeConnectTimeout, Message: "the site did not answer in time", Retryable: true, Host: host}
	}
	return &Failure{Stage: StageTransport, Code: CodeUnknown, Message: "the request could not be completed", Host: host}
}

func bounded(text string, n int) string {
	if len(text) <= n {
		return text
	}
	text = text[:n]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text
}

// Fetch reads one page and returns it with the structure a next step can use.
//
// Redirects are followed, but each hop is re-checked: only public HTTPS on port 443,
// inside the fetch allowlist when one is configured, at most five hops, and always
// inside the client timeout. The page carries where it was requested from, where it
// actually landed, when it was read, and the fragment the address carried — that is
// what makes a citation point at an observation instead of a guess.
func (c *Client) Fetch(ctx context.Context, value string) (Page, error) {
	if !c.FetchEnabled() {
		return Page{}, failure(StagePolicy, CodePolicyDenied, "web fetch is disabled on this host")
	}
	u, err := parseURL(value)
	if err != nil {
		return Page{}, err
	}
	anchor := withoutFragment(u)
	// An empty allowlist means the whole public HTTPS surface is readable; the
	// transport still pins DNS and rejects private or reserved addresses. A configured
	// list narrows that surface explicitly.
	if len(c.hosts) > 0 && !c.hosts[u.Hostname()] {
		return Page{}, &Failure{Stage: StagePolicy, Code: CodePolicyDenied, Message: "this host is not in the fetch allowlist", Host: u.Hostname()}
	}
	response, err := c.get(ctx, u, requestSpec{agent: "ChatAgent/0.3", limit: pageLimit, policy: &requestPolicy{allowlist: true}})
	if err != nil {
		return Page{}, err
	}
	observed := u
	if response.FinalURL != nil {
		observed = response.FinalURL
	}
	stamp := func(page Page) Page {
		page.RequestedURL = u.String()
		page.Fragment = anchor
		page.Redirects = response.Hops
		page.FetchedAt = time.Now().UTC().Format(time.RFC3339)
		return page
	}
	if response.Kind == "text/html" {
		// Structure is parsed, not stripped: the headings, links and tables are what
		// make the next step possible. The base is where the bytes were served from,
		// or a relative link would resolve against an address that redirected away.
		page := ParsePage(observed.String(), response.Body, response.Truncated)
		// A page that asks a human to prove they are one has text, and returning that
		// text as the article would be a confident lie.
		if challengePage(page.Title, page.Content) {
			return Page{}, &Failure{Stage: StageContent, Code: CodeChallengeRequired, Message: "the site returned a verification page instead of the article; a human has to open it, retrying will not help", Host: observed.Hostname()}
		}
		// An empty shell is what a JavaScript application looks like to a reader that
		// does not run scripts. Retrying the same fetch cannot change that.
		if page.Kind == KindEmpty {
			return Page{}, &Failure{Stage: StageContent, Code: CodeNeedsRender, Message: "the page carries no readable text without running its scripts; this needs a rendering path", Host: observed.Hostname()}
		}
		if len(page.Content) > 12<<10 {
			page.Truncated = true
			page.Content = bounded(page.Content, 12<<10)
			page.TextBytes = len(page.Content)
		}
		return stamp(page), nil
	}
	if response.Kind != "text/plain" && response.Kind != "application/json" {
		return Page{}, &Failure{Stage: StageContent, Code: CodeUnsupportedType, Message: "the address serves " + response.Kind + ", which is not a readable page; a downloadable file needs the document path", Host: observed.Hostname()}
	}
	text := collapseWhitespace(string(response.Body))
	truncated := response.Truncated
	if len(text) > 12<<10 {
		truncated = true
		text = bounded(text, 12<<10)
	}
	return stamp(Page{URL: observed.String(), Content: text, Truncated: truncated, Kind: KindArticle, Parse: "good", Bytes: len(response.Body), TextBytes: len(text)}), nil
}

// ResultURL only validates a returned link; fetching still requires public DNS
// checks and the independent fetch allowlist.
func ResultURL(value string) (string, error) {
	u, err := parseURL(value)
	if err != nil {
		return "", err
	}
	withoutFragment(u)
	return u.String(), nil
}

// Download reads the raw bytes of one public HTTPS address.
//
// It exists because the confined shell has no sockets: a task that needs a file
// from the web must get it through the same egress checks as every other request,
// not by opening a connection of its own. The address still has to pass the policy
// that guards a page read - public DNS, no private or reserved destination, bounded
// redirects - only the accepted content types and the size differ, because the
// caller asked for bytes rather than for something to read.
func (c *Client) Download(ctx context.Context, value string, maxBytes int64) ([]byte, string, error) {
	if c == nil || !c.FetchEnabled() {
		return nil, "", failure(StagePolicy, CodePolicyDenied, "web download is disabled on this host")
	}
	u, err := parseURL(value)
	if err != nil {
		return nil, "", err
	}
	withoutFragment(u)
	if len(c.hosts) > 0 && !c.hosts[u.Hostname()] {
		return nil, "", &Failure{Stage: StagePolicy, Code: CodePolicyDenied, Message: "this host is not in the fetch allowlist", Host: u.Hostname()}
	}
	if maxBytes <= 0 || maxBytes > 64<<20 {
		maxBytes = 16 << 20
	}
	response, err := c.get(ctx, u, requestSpec{agent: browserAgent, limit: maxBytes, accept: "*/*", policy: &requestPolicy{allowlist: true}})
	if err != nil {
		return nil, "", err
	}
	if response.Truncated {
		return nil, "", &Failure{Stage: StageContent, Code: CodeOutputTruncated, Message: "the file is larger than the download limit", Host: u.Hostname()}
	}
	return response.Body, response.Kind, nil
}

func (c *Client) Close() {
	if c != nil && c.http != nil {
		c.http.CloseIdleConnections()
	}
}
