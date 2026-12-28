package browser

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A failure report says what the page did, each line with its time: Chrome's
// media and log events, the page's console errors and uncaught exceptions,
// requests that failed or were refused, WebSockets that failed, each
// WebSocket message's type and URI (never its payload), and requests still
// waiting for an answer. URLs are reported without their query, which can
// carry tokens, and a URI's path segments that look like IDs or tokens are
// left out.

// keptRequests bounds the requests followed for a report; pendingAfter is
// how long a request waits before a report lists it.
const (
	keptRequests = 400
	pendingAfter = 5 * time.Second
)

// request is one request the page sent and has not had answered.
type request struct {
	url, kind string
	sent      time.Time
}

// reportURL is u without its query or fragment.
func reportURL(u string) string {
	p, err := url.Parse(u)
	if err != nil || p.Scheme == "data" || p.Scheme == "blob" {
		if i := strings.IndexAny(u, "?#,"); i >= 0 {
			return u[:i]
		}
		return u
	}
	p.RawQuery, p.Fragment = "", ""
	return p.String()
}

// pageLines are report lines for a page event that is not a media or log
// event: console errors and warnings, uncaught exceptions, and the page's
// requests, which follow c.requests. Called with c.mu held.
func (c *cdp) pageLines(method string, msg []byte, now time.Time) []string {
	var e struct {
		Params struct {
			RequestID string `json:"requestId"`
			Type      string `json:"type"`
			Request   struct {
				URL string `json:"url"`
			} `json:"request"`
			URL      string `json:"url"`
			Response struct {
				Status      int    `json:"status"`
				URL         string `json:"url"`
				Opcode      int    `json:"opcode"`
				PayloadData string `json:"payloadData"`
			} `json:"response"`
			ErrorText     string `json:"errorText"`
			BlockedReason string `json:"blockedReason"`
			Canceled      bool   `json:"canceled"`
			ErrorMessage  string `json:"errorMessage"`
			Args          []struct {
				Type        string          `json:"type"`
				Value       json.RawMessage `json:"value"`
				Description string          `json:"description"`
			} `json:"args"`
			ExceptionDetails struct {
				Text      string `json:"text"`
				Exception struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		} `json:"params"`
	}
	if json.Unmarshal(msg, &e) != nil {
		return nil
	}
	p := e.Params
	line := func(format string, args ...any) []string {
		s := fmt.Sprintf(format, args...)
		if len(s) > eventLineLimit {
			s = s[:eventLineLimit]
		}
		return []string{s}
	}
	switch method {
	case "Runtime.consoleAPICalled":
		if p.Type != "error" && p.Type != "warning" && p.Type != "assert" {
			return nil
		}
		parts := make([]string, 0, len(p.Args))
		for _, a := range p.Args {
			if a.Description != "" {
				parts = append(parts, a.Description)
			} else {
				parts = append(parts, string(a.Value))
			}
		}
		return line("console %s: %s", p.Type, strings.ReplaceAll(strings.Join(parts, " "), "\n", " "))
	case "Runtime.exceptionThrown":
		d := p.ExceptionDetails.Exception.Description
		if d == "" {
			d = p.ExceptionDetails.Text
		}
		return line("exception: %s", strings.ReplaceAll(d, "\n", " "))
	case "Network.requestWillBeSent":
		if _, ok := c.requests[p.RequestID]; !ok && len(c.requests) >= keptRequests {
			return nil
		}
		c.requests[p.RequestID] = request{url: reportURL(p.Request.URL), kind: p.Type, sent: now}
	case "Network.responseReceived":
		if p.Response.Status >= 400 {
			return line("network %d %s %s", p.Response.Status, p.Type, reportURL(p.Response.URL))
		}
	case "Network.loadingFinished":
		delete(c.requests, p.RequestID)
	case "Network.loadingFailed":
		r := c.requests[p.RequestID]
		delete(c.requests, p.RequestID)
		if p.Canceled {
			return nil
		}
		return line("network failed %s %s: %s %s", r.kind, r.url, p.ErrorText, p.BlockedReason)
	case "Network.webSocketCreated":
		c.requests[p.RequestID] = request{url: reportURL(p.URL), kind: "WebSocket", sent: now}
	case "Network.webSocketHandshakeResponseReceived":
		r := c.requests[p.RequestID]
		delete(c.requests, p.RequestID)
		if p.Response.Status != 101 {
			return line("websocket %d %s", p.Response.Status, r.url)
		}
	case "Network.webSocketFrameError":
		return line("websocket error %s", p.ErrorMessage)
	case "Network.webSocketClosed":
		delete(c.requests, p.RequestID)
	case "Network.webSocketFrameReceived", "Network.webSocketFrameSent":
		if p.Response.Opcode != 1 {
			return nil
		}
		var frame struct {
			Type     string            `json:"type"`
			URI      string            `json:"uri"`
			Payloads []json.RawMessage `json:"payloads"`
		}
		if json.Unmarshal([]byte(p.Response.PayloadData), &frame) != nil || frame.Type == "ping" || frame.Type == "pong" ||
			(frame.Type == "" && frame.URI == "") {
			return nil
		}
		way := "in"
		if method == "Network.webSocketFrameSent" {
			way = "out"
		}
		s := fmt.Sprintf("websocket %s %s %s", way, frame.Type, frameURI(frame.URI))
		if len(frame.Payloads) > 0 {
			payload, summary := payloadSummary(frame.Payloads[0])
			if _, ok := c.messages[frame.URI]; ok && way == "in" {
				c.messages[frame.URI] = payload
			}
			s += " " + summary
		}
		return line("%s", s)
	}
	return nil
}

// summaryKeys are the fields of a WebSocket message's payload a report
// lists: what a command or state update is and why, never who or what it
// names. A field is found up to summaryDepth objects deep.
var summaryKeys = map[string]bool{"type": true, "endpoint": true, "reason": true, "update_reason": true,
	"is_paused": true, "is_playing": true, "is_buffering": true, "is_system_initiated": true, "playback_status": true}

const (
	summaryDepth  = 4
	summaryFields = 10
)

// payloadSummary lists a payload's summaryKeys fields as key=value: a JSON
// object, or a string holding one in base64, gzipped or not. A payload that
// holds none says only its size.
func payloadSummary(raw json.RawMessage) (json.RawMessage, string) {
	data := []byte(raw)
	var text string
	if json.Unmarshal(raw, &text) == nil {
		decoded, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return nil, fmt.Sprintf("{%d characters}", len(text))
		}
		data = decoded
		if len(data) > 2 && data[0] == 0x1f && data[1] == 0x8b {
			if z, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
				if unzipped, err := io.ReadAll(io.LimitReader(z, 1<<20)); err == nil {
					data = unzipped
				}
			}
		}
	}
	var value any
	if json.Unmarshal(data, &value) != nil {
		return nil, fmt.Sprintf("{%d bytes}", len(data))
	}
	var fields []string
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > summaryDepth || len(fields) >= summaryFields {
			return
		}
		switch v := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				switch field := v[k].(type) {
				case string:
					if summaryKeys[k] && len(fields) < summaryFields {
						if len(field) > 40 {
							field = field[:40]
						}
						fields = append(fields, k+"="+field)
					}
				case bool:
					if summaryKeys[k] && len(fields) < summaryFields {
						fields = append(fields, fmt.Sprintf("%s=%t", k, field))
					}
				default:
					walk(field, depth+1)
				}
			}
		case []any:
			for _, item := range v {
				walk(item, depth+1)
			}
		}
	}
	walk(value, 0)
	if len(fields) == 0 {
		return data, fmt.Sprintf("{%d bytes}", len(data))
	}
	return data, "{" + strings.Join(fields, " ") + "}"
}

// idLike is a URI path segment that names an ID or token rather than a place.
var idLike = regexp.MustCompile(`^[A-Za-z0-9+%/=_-]{16,}$`)

// frameURI is a WebSocket message's URI without its query, its fragment, or
// path segments that look like IDs or tokens.
func frameURI(u string) string {
	u = reportURL(u)
	scheme, rest, found := strings.Cut(u, "://")
	if !found {
		rest, scheme = u, ""
	}
	parts := strings.Split(rest, "/")
	for i, part := range parts {
		if i > 0 && idLike.MatchString(part) {
			parts[i] = "…"
		}
	}
	if scheme == "" {
		return strings.Join(parts, "/")
	}
	return scheme + "://" + strings.Join(parts, "/")
}

// waiting lists the requests that have waited longer than pendingAfter,
// oldest first. Called with c.mu held.
func (c *cdp) waiting(now time.Time) []string {
	var old []request
	for _, r := range c.requests {
		if now.Sub(r.sent) > pendingAfter {
			old = append(old, r)
		}
	}
	slices.SortFunc(old, func(a, b request) int { return a.sent.Compare(b.sent) })
	out := make([]string, 0, len(old))
	for _, r := range old {
		out = append(out, fmt.Sprintf("network waiting %.0fs %s %s", now.Sub(r.sent).Seconds(), r.kind, r.url))
	}
	return out
}
