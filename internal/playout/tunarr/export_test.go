package tunarr

import "net/http"

// UseTransport sends both clients' requests through rt, so a test can serve them in memory. Each
// client keeps its own timeout.
func (t *Tunarr) UseTransport(rt http.RoundTripper) {
	t.http.Transport = rt
	t.bulkHTTP.Transport = rt
}
