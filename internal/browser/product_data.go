package browser

import "strconv"

// A plain read (Start.Plain, ProductDataContract) answers what stopped it
// as a PlainReadError: its code, and for a page that answered with an error
// its HTTP status. Nothing of a page's body is in it, ever: the code is the
// worker's, the status a number.
const (
	CodePlainRobots      = "robots_refused"     // the site's robots.txt doesn't allow the agent on the page, or couldn't be read
	CodePlainPacedClosed = "crawl_delay_closed" // the site's robots.txt asks for a longer pause than the agent keeps
	CodePlainRedirects   = "too_many_redirects" // more than MaxPlainRedirects redirects
	CodePlainStatus      = "page_status"        // the page answered an HTTP error (Status)
	CodePlainTooBig      = "page_too_big"       // the page is over MaxPlainPage bytes, decoded
	CodePlainNotHTML     = "page_not_html"      // the page isn't HTML
	CodePlainUnreachable = "page_unreachable"   // the page couldn't be reached, or not in time
	// A catalog read's (Start.Catalog): the page names no platform whose
	// public catalog the worker reads, or its catalog answer isn't one.
	CodeCatalogNone    = "no_catalog"     // the page's answer names no public catalog the worker reads
	CodeCatalogStatus  = "catalog_status" // the catalog answered an HTTP error (Status)
	CodeCatalogTooBig  = "catalog_too_big"
	CodeCatalogNotJSON = "catalog_not_json"
)

// The plain read's bounds: redirects followed, each checked as the first
// page is; the page's size, counted after it's decoded; the whole read's
// time, robots.txt and the site's spacing included.
const (
	MaxPlainRedirects = 5
	MaxPlainPage      = 2 << 20
	// MaxCatalog is a catalog answer's size, decoded.
	MaxCatalog = 256 << 10
)

// PlainReadError is why a plain read gave no page: Code is one of the
// CodePlain codes, or CodeBadURL, CodeSiteNotListed or CodeAddressPrivate
// (a redirect's, or the page's, address); Status is the page's HTTP status
// for CodePlainStatus.
type PlainReadError struct {
	Code   string
	Status int
}

func (e *PlainReadError) Error() string {
	if e.Code == CodePlainStatus {
		return "the page answered HTTP " + strconv.Itoa(e.Status)
	}
	if e.Code == CodeCatalogStatus {
		return "the shop's catalog answered HTTP " + strconv.Itoa(e.Status)
	}
	return "the page wasn't read: " + e.Code
}
