package ghpr

// API makes one authenticated GitHub REST call, for callers that need something other than a pull request.
func (c *Client) API(method, path string, in, out any) error { return c.do(method, path, in, out) }
