package browser

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// tapPage sends a service's requests the ways web players do: fetch with a
// JSON body, fetch with a Request object, XMLHttpRequest, and a GET with the
// operation in the URL. Its token changes between requests.
const tapPage = `<!doctype html><script>
const send = async () => {
	const post = (op, vars, token) => ({method: "POST", headers: {"content-type": "application/json", authorization: token},
		body: JSON.stringify({operationName: op, variables: vars, extensions: {hash: "h"}})});
	await (await fetch("/pathfinder/v2/query", post("searchTracks", {searchTerm: "Hello", limit: 10}, "Bearer 1"))).json();
	await (await fetch(new Request("/pathfinder/v2/query", post("fetchPlaylist", {uri: "spotify:playlist:P", offset: 0}, "Bearer 2")))).text();
	await new Promise((done) => {
		const x = new XMLHttpRequest();
		x.open("POST", "/pathfinder/v2/query");
		x.setRequestHeader("authorization", "Bearer 3");
		x.responseType = "json";
		x.onload = done;
		x.send(JSON.stringify({operationName: "getAlbum", variables: {uri: "spotify:album:A", offset: 0}}));
	});
	await fetch("/pathfinder/v1/query?operationName=libraryV3&variables=" + encodeURIComponent(JSON.stringify({offset: 0})), {headers: {authorization: "Bearer 4"}});
	await fetch("/elsewhere", {headers: {authorization: "Bearer 5"}});
	document.title = "sent";
};
send();
</script>`

// tapService answers each operation with its operation name, its variables
// and the authorization it was sent with.
type tapService struct {
	mu   sync.Mutex
	seen []string
}

func (s *tapService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" {
		w.Header().Set("content-type", "text/html")
		io.WriteString(w, tapPage)
		return
	}
	var q struct {
		Op   string          `json:"operationName"`
		Vars json.RawMessage `json:"variables"`
	}
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&q)
	} else {
		q.Op, q.Vars = r.URL.Query().Get("operationName"), json.RawMessage(r.URL.Query().Get("variables"))
	}
	answer := q.Op + " " + string(q.Vars) + " " + r.Header.Get("authorization")
	s.mu.Lock()
	s.seen = append(s.seen, answer)
	s.mu.Unlock()
	json.NewEncoder(w).Encode(map[string]string{"answer": answer})
}

func TestTheTapKeepsThePagesAnswersAndRepeatsItsRequests(t *testing.T) {
	if Chrome() == "" {
		t.Skip("PIXELBRITE_CHROME names no Google Chrome")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // a hang guard
	defer cancel()
	service := &tapService{}
	srv := httptest.NewServer(service)
	defer srv.Close()
	b, err := Launch(ctx, Chrome(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	tap := Tap{Name: "__pbTest", Hosts: []string{"127.0.0.1"}, Headers: []string{"authorization"}, Rules: []TapRule{
		{Path: "/pathfinder/", Operation: "searchTracks", Key: []string{"searchTerm", "offset"}, Fold: []string{"searchTerm"},
			Default: map[string]any{"offset": 0}, Kept: 4},
		{Path: "/pathfinder/", Key: []string{"uri", "offset"}, Kept: 3},
	}}
	start := time.Now()
	if err := tap.Install(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := b.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	navigated := time.Since(start)
	for title := ""; title != "sent" && ctx.Err() == nil; {
		_ = b.Eval(ctx, `document.title`, &title)
	}
	sentAt := time.Since(start)
	answer := func(op string, vars map[string]any) string {
		t.Helper()
		a, ok, err := tap.Answer(ctx, b, op, vars, 5*time.Second)
		if err != nil || !ok || a.Status != 200 {
			var state any
			stateErr := b.Eval(ctx, `(() => { const pb = globalThis.__pbTest; return {title: document.title, at: performance.now(), last: pb ? [...pb.last.keys()] : null, failures: pb && pb.failures, kept: pb ? pb.answers.map((m) => [...m.keys()]) : null}; })()`, &state)
			service.mu.Lock()
			seen := append([]string(nil), service.seen...)
			service.mu.Unlock()
			t.Fatalf("%s %v after %s: %+v, kept %v, %v\nthe tap: %v (%v)\nthe service saw: %q", op, vars, time.Since(start), a, ok, err, state, stateErr, seen)
		}
		return a.Body
	}

	// A search answer is found by its term in any case and spacing.
	if got := answer("searchTracks", map[string]any{"searchTerm": "  hELLO ", "offset": 0}); !strings.Contains(got, `\"searchTerm\":\"Hello\"`) {
		t.Errorf("searchTracks answer %s", got)
	}
	// A Request object's body, an XMLHttpRequest's JSON and a GET's URL.
	if got := answer("fetchPlaylist", map[string]any{"uri": "spotify:playlist:P", "offset": 0}); !strings.Contains(got, "Bearer 2") {
		t.Errorf("fetchPlaylist answer %s", got)
	}
	if got := answer("getAlbum", map[string]any{"uri": "spotify:album:A", "offset": 0}); !strings.Contains(got, "Bearer 3") {
		t.Errorf("getAlbum answer %s", got)
	}
	if got := answer("libraryV3", map[string]any{"offset": 0}); !strings.Contains(got, "Bearer 4") {
		t.Errorf("libraryV3 answer %s", got)
	}
	// Another key is not that answer: none arrives, and the wait ends.
	if a, ok, err := tap.Answer(ctx, b, "fetchPlaylist", map[string]any{"uri": "spotify:playlist:Q", "offset": 0}, 100*time.Millisecond); ok || err != nil {
		t.Errorf("an answer never sent = %+v, %v, %v", a, ok, err)
	}
	sent, err := tap.Sent(ctx, b)
	if err != nil || sent.Headers["authorization"] != "Bearer 5" || len(sent.Origins) != 1 || sent.Origins[0] != srv.URL || len(sent.Failures) != 0 {
		t.Errorf("sent %+v, %v", sent, err)
	}

	// A replay is the page's last request with new variables and the latest
	// token, and its answer is kept.
	replayStart := time.Now()
	a, err := tap.Replay(ctx, b, "fetchPlaylist", map[string]any{"offset": 25})
	replayed := time.Since(replayStart)
	if err != nil || a.Status != 200 || !strings.Contains(a.Body, `{\"uri\":\"spotify:playlist:P\",\"offset\":25} Bearer 5`) {
		t.Fatalf("replay = %+v, %v", a, err)
	}
	if got := answer("fetchPlaylist", map[string]any{"uri": "spotify:playlist:P", "offset": 25}); got != a.Body {
		t.Errorf("the replay's answer was not kept: %s", got)
	}
	if a, err := tap.Replay(ctx, b, "libraryV3", map[string]any{"offset": 50}); err != nil || !strings.Contains(a.Body, `{\"offset\":50} Bearer 5`) {
		t.Errorf("GET replay = %+v, %v", a, err)
	}
	if _, err := tap.Replay(ctx, b, "neverSent", nil); !errors.Is(err, ErrNoRequest) {
		t.Errorf("replaying an operation never sent = %v", err)
	}
	// The second rule keeps three answers: after the two replays, the oldest
	// of five is gone.
	if _, ok, _ := tap.Answer(ctx, b, "fetchPlaylist", map[string]any{"uri": "spotify:playlist:P", "offset": 0}, 0); ok {
		t.Error("the rule kept more answers than its limit")
	}
	t.Logf("navigated %s and the page had sent everything %s after the tap was installed; a replay took %s", navigated, sentAt, replayed)
}
