package ghpr

// Call makes one authenticated GitHub REST call, for callers that need something other than a pull request.
func (c *Client) Call(method, path string, in, out any) error { return c.do(method, path, in, out) }
