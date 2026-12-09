package claude

import "net/http"

// SetTransport replaces the HTTP transport; Mogu uses it only to keep tests
// off the network. Redirects stay disabled and the endpoint stays fixed.
func (c *Client) SetTransport(rt http.RoundTripper) { c.http.Transport = rt }
