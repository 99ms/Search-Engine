// Package crawler fetches bounded same-origin HTML using validated IP connections.
package crawler

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/temoto/robotstxt"
	"search-engine/internal/ingest"
	"search-engine/pkg/engine"
)

type Options struct {
	Seed      string   `json:"seed"`
	Depth     int      `json:"depth"`
	Pages     int      `json:"pages"`
	TimeoutMS int      `json:"timeout_ms"`
	DelayMS   int      `json:"delay_ms"`
	MaxBytes  int64    `json:"max_bytes"`
	Include   []string `json:"include"`
	Exclude   []string `json:"exclude"`
}

type Policy struct {
	InternalOrigins []string
	UserAgent       string
	MaxPages        int
}

type Progress struct {
	Discovered int      `json:"discovered"`
	Processed  int      `json:"processed"`
	Indexed    int      `json:"indexed"`
	Skipped    int      `json:"skipped"`
	Errors     []string `json:"errors"`
}

type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

var deniedRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func allowedAddress(ip netip.Addr, internal bool) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	if ip == netip.MustParseAddr("168.63.129.16") || ip == netip.MustParseAddr("fd00:ec2::254") {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() {
		return internal
	}
	if !ip.IsGlobalUnicast() {
		return false
	}
	if ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, blocked := range deniedRanges {
		if blocked.Contains(ip) {
			return false
		}
	}
	return true
}

func normalize(input string) (*url.URL, error) {
	if len(input) > 4096 {
		return nil, engine.ErrLimit
	}
	u, err := url.Parse(input)
	if err != nil || u == nil || u.Opaque != "" || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.ContainsAny(u.Host, "\\%") || strings.ContainsAny(u.Path, "\\\x00") {
		return nil, fmt.Errorf("%w: expected an HTTP(S) URL without credentials", engine.ErrInvalid)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return nil, engine.ErrInvalid
	}
	port := u.Port()
	if strings.HasSuffix(u.Host, ":") {
		return nil, engine.ErrInvalid
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, engine.ErrInvalid
		}
		port = strconv.Itoa(n)
	}
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	if u.Path == "" {
		u.Path = "/"
	}
	u.Fragment, u.RawFragment = "", ""
	u.ForceQuery = false
	return u, nil
}

func origin(u *url.URL) string { return u.Scheme + "://" + u.Host }

func ValidatePolicy(p Policy) error {
	for _, allowed := range p.InternalOrigins {
		u, err := normalize(allowed)
		if err != nil || u.Path != "/" || u.RawQuery != "" || origin(u) != allowed {
			return fmt.Errorf("%w: internal crawl origin must be a normalized origin such as http://localhost:8081", engine.ErrInvalid)
		}
	}
	if strings.ContainsAny(p.UserAgent, "\r\n") || len(p.UserAgent) > 256 || p.MaxPages < 0 || p.MaxPages > 500 {
		return engine.ErrInvalid
	}
	return nil
}

func Validate(o *Options, p Policy) error {
	if _, err := normalize(o.Seed); err != nil {
		return err
	}
	cap := p.MaxPages
	if cap == 0 {
		cap = 100
	}
	if o.Pages == 0 {
		o.Pages = min(cap, 25)
	}
	if o.TimeoutMS == 0 {
		o.TimeoutMS = 5000
	}
	if o.DelayMS == 0 {
		o.DelayMS = 500
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 2 << 20
	}
	if o.Pages < 1 || o.Pages > cap || o.Depth < 0 || o.Depth > 8 || o.TimeoutMS < 100 || o.TimeoutMS > 30000 || o.DelayMS < 100 || o.DelayMS > 60000 || o.MaxBytes < 1024 || o.MaxBytes > 8<<20 || len(o.Include)+len(o.Exclude) > 32 {
		return fmt.Errorf("%w: crawl limits out of range", engine.ErrInvalid)
	}
	for _, pattern := range append(slices.Clone(o.Include), o.Exclude...) {
		if len(pattern) > 256 {
			return engine.ErrLimit
		}
		if _, err := path.Match(pattern, ""); err != nil {
			return fmt.Errorf("%w: invalid crawl path pattern", engine.ErrInvalid)
		}
	}
	return nil
}

func validatedDial(ctx context.Context, resolver Resolver, internal bool, expectedHost string, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if host != expectedHost {
		return nil, errors.New("unexpected outbound hostname")
	}
	var addresses []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addresses = []netip.Addr{ip}
	} else {
		addresses, err = resolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	if len(addresses) == 0 || len(addresses) > 32 {
		return nil, errors.New("invalid DNS answer size")
	}
	for _, ip := range addresses {
		if !allowedAddress(ip, internal) {
			return nil, errors.New("outbound destination is blocked")
		}
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	for _, ip := range addresses {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if dialErr == nil {
			return conn, nil
		}
		err = dialErr
	}
	return nil, err
}

func pathAllowed(o Options, p string) bool {
	for _, pattern := range o.Exclude {
		if ok, _ := path.Match(pattern, p); ok {
			return false
		}
	}
	if len(o.Include) == 0 {
		return true
	}
	for _, pattern := range o.Include {
		if ok, _ := path.Match(pattern, p); ok {
			return true
		}
	}
	return false
}

func retryDelay(header string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseInt(header, 10, 32); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if date, err := http.ParseTime(header); err == nil {
		return max(0, date.Sub(now))
	}
	return 0
}

func waitUntil(ctx context.Context, next time.Time) error {
	delay := time.Until(next)
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type crawlItem struct {
	u     *url.URL
	depth int
}

func Crawl(ctx context.Context, e *engine.Engine, index string, o Options, p Policy, report func(Progress) error) error {
	if err := Validate(&o, p); err != nil {
		return err
	}
	if err := ValidatePolicy(p); err != nil {
		return err
	}
	seed, err := normalize(o.Seed)
	if err != nil {
		return err
	}
	internal := slices.Contains(p.InternalOrigins, origin(seed))
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return validatedDial(ctx, net.DefaultResolver, internal, seed.Hostname(), network, address)
	}, MaxResponseHeaderBytes: 1 << 16}
	defer transport.CloseIdleConnections()
	agent := p.UserAgent
	if agent == "" {
		agent = "SearchEngineBot/1.0"
	}
	var next time.Time
	delay := time.Duration(o.DelayMS) * time.Millisecond
	var group *robotstxt.Group
	client := &http.Client{Transport: transport, Timeout: time.Duration(o.TimeoutMS) * time.Millisecond}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		u, err := normalize(req.URL.String())
		if err != nil || len(via) >= 6 || origin(u) != origin(seed) {
			return errors.New("redirect violates crawl origin or redirect limit")
		}
		if group != nil && (!group.Test(u.EscapedPath()) || !pathAllowed(o, u.Path)) {
			return errors.New("redirect path is excluded")
		}
		if err := waitUntil(req.Context(), next); err != nil {
			return err
		}
		next = time.Now().Add(delay)
		req.URL = u
		return nil
	}
	fetch := func(u *url.URL) (*http.Response, error) {
		if err := waitUntil(ctx, next); err != nil {
			return nil, err
		}
		next = time.Now().Add(delay)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", agent)
		response, err := client.Do(req)
		if err == nil {
			if pause := retryDelay(response.Header.Get("Retry-After"), time.Now()); pause > 0 {
				next = time.Now().Add(max(delay, pause))
			}
		}
		return response, err
	}
	robots := *seed
	robots.Path = "/robots.txt"
	robots.RawPath, robots.RawQuery = "", ""
	r, err := fetch(&robots)
	if err != nil {
		return fmt.Errorf("fetch robots.txt: %w", err)
	}
	switch {
	case r.StatusCode == 404 || r.StatusCode == 410:
		r.Body.Close()
	case r.StatusCode == 200:
		raw, err := ingest.ReadLimited(r.Body, 512<<10)
		r.Body.Close()
		if err != nil {
			return fmt.Errorf("read robots.txt: %w", err)
		}
		rules, err := robotstxt.FromBytes(raw)
		if err != nil {
			return fmt.Errorf("parse robots.txt: %w", err)
		}
		group = rules.FindGroup(agent)
		if group != nil && group.CrawlDelay > delay {
			delay = group.CrawlDelay
		}
	default:
		r.Body.Close()
		return fmt.Errorf("robots.txt returned HTTP %d", r.StatusCode)
	}
	queue := []crawlItem{{seed, 0}}
	seen := map[string]bool{seed.String(): true}
	indexed := map[string]bool{}
	stats := Progress{Discovered: 1, Errors: []string{}}
	skip := func(message string) {
		stats.Skipped++
		if len(stats.Errors) < 50 {
			stats.Errors = append(stats.Errors, message)
		}
	}
	visit := func(item crawlItem) error {
		if !pathAllowed(o, item.u.Path) || (group != nil && !group.Test(item.u.EscapedPath())) {
			skip("excluded by crawl path or robots.txt")
			return nil
		}
		response, err := fetch(item.u)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			return fmt.Errorf("HTTP %d", response.StatusCode)
		}
		media := strings.ToLower(strings.TrimSpace(strings.SplitN(response.Header.Get("Content-Type"), ";", 2)[0]))
		if media != "text/html" && media != "application/xhtml+xml" {
			skip("unsupported response content type")
			return nil
		}
		final, err := normalize(response.Request.URL.String())
		if err != nil {
			return err
		}
		seen[final.String()] = true
		if indexed[final.String()] {
			stats.Skipped++
			return nil
		}
		raw, err := ingest.ReadLimited(response.Body, o.MaxBytes)
		if err != nil {
			return err
		}
		page, err := ingest.HTML(strings.NewReader(string(raw)), 1<<20)
		if err != nil {
			return err
		}
		canonical := final
		if reference, err := final.Parse(page.Canonical); page.Canonical != "" && err == nil {
			if u, err := normalize(reference.String()); err == nil && origin(u) == origin(seed) && pathAllowed(o, u.Path) && (group == nil || group.Test(u.EscapedPath())) {
				canonical = u
			}
		}
		seen[canonical.String()] = true
		if indexed[canonical.String()] {
			stats.Skipped++
		} else if strings.TrimSpace(page.Content) == "" {
			skip("page has no extractable text")
		} else {
			title := page.Title
			if title == "" {
				title = canonical.Path
			}
			d := engine.Document{Source: canonical.String(), SourceType: "website", ContentType: "text/html", Title: title, Content: page.Content, Language: page.Language}
			if page.Description != "" {
				d.Metadata = map[string]any{"description": page.Description}
			}
			if _, err = e.Upsert(ctx, index, []engine.Document{d}); err != nil {
				return err
			}
			indexed[canonical.String()] = true
			indexed[final.String()] = true
			stats.Indexed++
		}
		if item.depth < o.Depth {
			for _, link := range page.Links {
				if len(queue) >= o.Pages {
					break
				}
				ref, err := final.Parse(link)
				if err != nil {
					continue
				}
				u, err := normalize(ref.String())
				if err != nil || origin(u) != origin(seed) || seen[u.String()] || !pathAllowed(o, u.Path) {
					continue
				}
				seen[u.String()] = true
				queue = append(queue, crawlItem{u, item.depth + 1})
				stats.Discovered++
			}
		}
		return nil
	}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		stats.Processed++
		if err := visit(queue[i]); err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, engine.ErrNotFound) {
				return err
			}
			skip(queue[i].u.EscapedPath() + ": " + err.Error())
		}
		if report != nil {
			if err := report(stats); err != nil {
				return err
			}
		}
	}
	if stats.Indexed == 0 {
		return fmt.Errorf("no pages indexed (%d skipped)", stats.Skipped)
	}
	return nil
}
