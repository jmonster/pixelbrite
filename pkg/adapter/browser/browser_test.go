package browser

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestCookiesReachChromeAsTheBrowserStoredThem(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	later := now.Add(365 * 24 * time.Hour)
	dc, ok := CookieFrom(&http.Cookie{Domain: ".example.com", Name: "session", Value: "s", Path: "/", Expires: later, Secure: true}, "open.example.com", now)
	if !ok || dc.Domain != ".example.com" || dc.URL != "" || !dc.Secure || dc.Expires != float64(later.Unix()) {
		t.Errorf("domain cookie = %+v", dc)
	}
	device, _ := CookieFrom(&http.Cookie{Domain: ".example.com", Name: "__Host-device_id", Value: "dev", Path: "/", Expires: later}, "open.example.com", now)
	if device.Domain != "" || device.URL != "https://open.example.com/" {
		t.Errorf("__Host- cookie = %+v, want host-only on open.example.com", device)
	}
	host, _ := CookieFrom(&http.Cookie{Name: "host_only", Value: "h", SameSite: http.SameSiteLaxMode}, "open.example.com", now)
	if host.Domain != "" || host.URL != "https://open.example.com/" || host.Path != "/" || host.SameSite != "Lax" || host.Expires != 0 {
		t.Errorf("host-only session cookie = %+v", host)
	}
	if _, ok := CookieFrom(&http.Cookie{Domain: ".example.com", Name: "old", Value: "x", Expires: now}, "open.example.com", now); ok {
		t.Error("an expired cookie reached Chrome")
	}
}

// fakeChrome answers DevTools calls on a pipe as Chrome does: each message
// NUL-terminated, events interleaved with replies.
func fakeChrome(t *testing.T, commands io.Reader, replies io.Writer) {
	br := bufio.NewReader(commands)
	for {
		msg, err := br.ReadBytes(0)
		if err != nil {
			return
		}
		var call struct {
			ID        int64  `json:"id"`
			Method    string `json:"method"`
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(msg[:len(msg)-1], &call); err != nil {
			t.Errorf("command is not JSON: %q", msg)
			return
		}
		event, _ := json.Marshal(map[string]any{"method": "Page.frameNavigated", "params": map[string]any{}})
		var reply []byte
		if call.Method == "Fail" {
			reply, _ = json.Marshal(map[string]any{"id": call.ID, "error": map[string]any{"code": -32000, "message": "no"}})
		} else {
			reply, _ = json.Marshal(map[string]any{"id": call.ID, "result": map[string]any{"method": call.Method, "session": call.SessionID}})
		}
		_, _ = replies.Write(append(append(event, 0), append(reply, 0)...))
	}
}

func TestDevToolsPipeMatchesRepliesToCalls(t *testing.T) {
	cmdR, cmdW := io.Pipe()
	replyR, replyW := io.Pipe()
	go fakeChrome(t, cmdR, replyW)
	c := newCDP(cmdW, replyR)
	ctx := context.Background()
	var got struct{ Method, Session string }
	if err := c.call(ctx, "S1", "Runtime.evaluate", map[string]any{"expression": "1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Method != "Runtime.evaluate" || got.Session != "S1" {
		t.Errorf("page call answered as %+v", got)
	}
	if err := c.call(ctx, "", "Browser.getVersion", nil, &got); err != nil || got.Session != "" {
		t.Errorf("browser call: %v, %+v", err, got)
	}
	if err := c.call(ctx, "", "Fail", nil, nil); err == nil {
		t.Error("a refused call succeeded")
	}
	replyW.Close()
	if err := c.call(ctx, "", "Browser.getVersion", nil, nil); err == nil {
		t.Error("a call after Chrome closed the pipe succeeded")
	}
}

// Runs where PIXELBRITE_CHROME names a Google Chrome; the page is a data:
// URL, so nothing leaves the computer.
func TestScriptsRunBeforeEachDocument(t *testing.T) {
	if Chrome() == "" {
		t.Skip("PIXELBRITE_CHROME names no Google Chrome")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b, err := Launch(ctx, Chrome(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.OnNewDocument(ctx, `globalThis.hooked = true`); err != nil {
		t.Fatal(err)
	}
	if err := b.Navigate(ctx, `data:text/html,<script>document.title = String(globalThis.hooked)</script>`); err != nil {
		t.Fatal(err)
	}
	title := ""
	for title != "true" && ctx.Err() == nil {
		_ = b.Eval(ctx, `document.title`, &title)
		if title == "undefined" {
			t.Fatal("the page's own script ran before the OnNewDocument script")
		}
	}
	if title != "true" {
		t.Fatalf("title %q", title)
	}
}

func TestAProfileIsSeededOnlyWhenNewOrAfterReseed(t *testing.T) {
	k := &Keeper{Profile: filepath.Join(t.TempDir(), "chrome")}
	if !k.seeding() {
		t.Error("a new profile is not seeded")
	}
	if err := os.MkdirAll(k.Profile, 0o700); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(k.Profile, "Cookies")
	if err := os.WriteFile(kept, []byte("rotated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if k.seeding() {
		t.Error("a profile Chrome made is seeded again")
	}
	if err := k.Reseed(); err != nil {
		t.Fatal(err)
	}
	if !k.seeding() {
		t.Error("a new sign-in is not seeded")
	}
	if b, err := os.ReadFile(kept); err != nil || string(b) != "rotated" {
		t.Errorf("Reseed lost the profile: %q %v", b, err)
	}
	if err := k.Reset(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(k.Profile); !os.IsNotExist(err) {
		t.Errorf("Reset kept the profile: %v", err)
	}
}

func TestMediaEventsKeepEveryEntryOfABatch(t *testing.T) {
	long := strings.Repeat("x", 500)
	batch := `{"method":"Media.playerEventsAdded","params":{"playerId":"6EDB81C6311C","events":[` +
		`{"timestamp":1,"value":"{\"event\":\"kLoad\",\"url\":\"` + long + `\"}"},{"timestamp":2,"value":"{\"event\":\"kPlay\"}"}]}}`
	got := eventLines("Media.playerEventsAdded", []byte(batch))
	if len(got) != 2 || !strings.HasPrefix(got[0], `media 6EDB81 event {"event":"kLoad"`) || len(got[0]) != eventLineLimit ||
		got[1] != `media 6EDB81 event {"event":"kPlay"}` {
		t.Errorf("batch lines = %q", got)
	}
	errs := `{"method":"Media.playerErrorsRaised","params":{"playerId":"AB","errors":[{"errorType":"PipelineStatus","code":3,"data":{"k":1}}]}}`
	if got := eventLines("Media.playerErrorsRaised", []byte(errs)); len(got) != 1 || got[0] != `media AB error PipelineStatus 3 {"k":1}` {
		t.Errorf("error lines = %q", got)
	}
	if got := eventLines("Page.frameNavigated", []byte(`{}`)); got != nil {
		t.Errorf("page event kept: %q", got)
	}
}

func TestRepeatedEventsAreKeptOnceWithTheirTimes(t *testing.T) {
	r, w := io.Pipe()
	_, commands := io.Pipe()
	c := newCDP(commands, r)
	send := func(msg string) { _, _ = w.Write(append([]byte(msg), 0)) }
	for range 3 {
		send(`{"method":"Runtime.consoleAPICalled","params":{"type":"error","args":[{"type":"string","value":"same"}]}}`)
	}
	send(`{"method":"Runtime.consoleAPICalled","params":{"type":"error","args":[{"type":"string","value":"other"}]}}`)
	_ = w.Close()
	<-c.closed
	got := c.recent()
	if len(got) != 2 || !regexp.MustCompile(`^\d\d:\d\d:\d\d\.\d{3} console error: "same" \(×3, last \d\d:\d\d:\d\d\.\d{3}\)$`).MatchString(got[0]) ||
		!strings.HasSuffix(got[1], ` console error: "other"`) {
		t.Errorf("events = %q", got)
	}
}

func TestReportFollowsThePagesRequests(t *testing.T) {
	c := &cdp{requests: map[string]request{}}
	t0 := time.Now()
	feed := func(method, params string, at time.Time) []string {
		return c.pageLines(method, []byte(`{"method":"`+method+`","params":`+params+`}`), at)
	}
	feed("Network.requestWillBeSent", `{"requestId":"1","type":"Fetch","request":{"url":"https://a.example/x?token=secret"}}`, t0)
	feed("Network.requestWillBeSent", `{"requestId":"2","type":"Script","request":{"url":"https://a.example/s.js"}}`, t0)
	feed("Network.loadingFinished", `{"requestId":"2"}`, t0)
	feed("Network.webSocketCreated", `{"requestId":"3","url":"wss://dealer.example/?access_token=secret"}`, t0)
	if got := feed("Network.webSocketHandshakeResponseReceived", `{"requestId":"3","response":{"status":403}}`, t0); len(got) != 1 || got[0] != "websocket 403 wss://dealer.example/" {
		t.Errorf("refused websocket = %q", got)
	}
	if got := feed("Network.responseReceived", `{"requestId":"4","type":"XHR","response":{"status":404,"url":"https://a.example/gone?k=v"}}`, t0); len(got) != 1 || got[0] != "network 404 XHR https://a.example/gone" {
		t.Errorf("404 = %q", got)
	}
	if got := feed("Runtime.consoleAPICalled", `{"type":"error","args":[{"type":"string","value":"EME failed"},{"type":"object","description":"Error: x\n at y"}]}`, t0); len(got) != 1 || got[0] != `console error: "EME failed" Error: x  at y` {
		t.Errorf("console = %q", got)
	}
	if got := feed("Runtime.consoleAPICalled", `{"type":"log","args":[{"type":"string","value":"hi"}]}`, t0); got != nil {
		t.Errorf("console log kept: %q", got)
	}
	frame := func(method, payload string, opcode int) []string {
		data, _ := json.Marshal(payload)
		return feed(method, fmt.Sprintf(`{"requestId":"3","response":{"opcode":%d,"payloadData":%s}}`, opcode, data), t0)
	}
	if got := frame("Network.webSocketFrameReceived", `{"type":"message","uri":"hm://connect-state/v1/cluster","payloads":["secret"]}`, 1); len(got) != 1 ||
		got[0] != "websocket in message hm://connect-state/v1/cluster {6 characters}" {
		t.Errorf("cluster message = %q", got)
	}
	if got := frame("Network.webSocketFrameReceived", `{"type":"message","uri":"hm://pusher/v1/connections/NWFkYTJlOTUtZmI2Ni00ZTY4LWE4%3D?x=1"}`, 1); len(got) != 1 ||
		got[0] != "websocket in message hm://pusher/v1/connections/…" {
		t.Errorf("connection message = %q", got)
	}
	var zipped bytes.Buffer
	z := gzip.NewWriter(&zipped)
	_, _ = z.Write([]byte(`{"update_reason":"DEVICE_STATE_CHANGED","cluster":{"active_device_id":"abc","player_state":{"is_paused":true,"track":{"uri":"spotify:track:x"}}}}`))
	_ = z.Close()
	c.messages = map[string]json.RawMessage{"hm://connect-state/v1/cluster": nil}
	cluster := `{"type":"message","uri":"hm://connect-state/v1/cluster","payloads":["` + base64.StdEncoding.EncodeToString(zipped.Bytes()) + `"]}`
	if got := frame("Network.webSocketFrameReceived", cluster, 1); len(got) != 1 ||
		got[0] != "websocket in message hm://connect-state/v1/cluster {is_paused=true update_reason=DEVICE_STATE_CHANGED}" {
		t.Errorf("cluster summary = %q", got)
	}
	if !bytes.Contains(c.messages["hm://connect-state/v1/cluster"], []byte("spotify:track:x")) {
		t.Fatal("compressed player identity missing")
	}
	if got := frame("Network.webSocketFrameReceived", `{"type":"message","uri":"hm://track-playback/v1/command","payloads":[{"type":"pause","seq":3}]}`, 1); len(got) != 1 ||
		got[0] != "websocket in message hm://track-playback/v1/command {type=pause}" {
		t.Errorf("command summary = %q", got)
	}
	if got := frame("Network.webSocketFrameSent", `{"type":"ping"}`, 1); got != nil {
		t.Errorf("ping kept: %q", got)
	}
	if got := frame("Network.webSocketFrameReceived", `AAEC`, 2); got != nil {
		t.Errorf("binary frame kept: %q", got)
	}
	if got := c.waiting(t0.Add(pendingAfter / 2)); len(got) != 0 {
		t.Errorf("fresh requests reported waiting: %q", got)
	}
	if got := c.waiting(t0.Add(2 * pendingAfter)); len(got) != 1 || got[0] != "network waiting 10s Fetch https://a.example/x" {
		t.Errorf("waiting = %q", got)
	}
}
