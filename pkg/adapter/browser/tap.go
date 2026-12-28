package browser

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Tap watches what a web player's page sends to a service and keeps what it
// receives, so an adapter reads the page's own answers and repeats the
// page's own requests instead of sending any of its own. Install it before
// the page loads.
//
// It records the last value of each of Headers the page sent to Hosts and the
// origins it sent them to. For GraphQL-style requests (an operation name and
// variables, in a JSON body or in the URL's operationName and variables
// parameters) to a path a rule names, it keeps each operation's last request
// and, for the operations a rule covers, the last answers by the rule's key
// variables. Requests made with fetch, with a Request object or not, and
// with XMLHttpRequest are seen alike.
//
// In the page, globalThis[Name] holds headers (the last value of each
// recorded header), origins, answer(op, vars), wait(op, vars, ms), which
// resolves to the answer or null, and replay(op, vars), for an adapter's own
// scripts.
type Tap struct {
	// Name is the page global that holds the tap, such as "__pbSpotify".
	Name string `json:"name"`
	// Hosts are the hosts watched, each with its subdomains.
	Hosts []string `json:"hosts"`
	// Headers are the request headers recorded, in lower case.
	Headers []string `json:"headers"`
	// Rules say which answers are kept.
	Rules []TapRule `json:"rules"`
}

// TapRule keeps the answers to operations sent to a path.
type TapRule struct {
	// Path is part of the request's path, such as "/pathfinder/".
	Path string `json:"path"`
	// Operation is the operation kept; "" keeps every operation sent to Path
	// that no other rule names.
	Operation string `json:"op"`
	// Key are the variables that tell one answer from another. An answer is
	// kept by its operation and their values; a missing variable is null.
	Key []string `json:"key"`
	// Fold are the Key variables compared without case or surrounding space.
	Fold []string `json:"fold"`
	// Default are values for Key variables a request leaves out, such as an
	// offset of 0 on a first page.
	Default map[string]any `json:"default"`
	// Kept is how many answers the rule keeps, the oldest dropped first.
	Kept int `json:"kept"`
}

// Answer is an answer the page received.
type Answer struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// Sent is what the page last sent to the tap's hosts.
type Sent struct {
	// Headers are the last value of each recorded header.
	Headers map[string]string `json:"headers"`
	// Origins are the origins those headers were sent to, latest first.
	Origins []string `json:"origins"`
	// Failures are the tap's last failures to read a request or an answer.
	Failures []string `json:"failures"`
}

// ErrNoRequest is a replay of an operation the page has not sent.
var ErrNoRequest = errors.New("the page has not sent that request")

// Install adds the tap to every document b loads from now on.
func (t Tap) Install(ctx context.Context, b *Browser) error {
	return b.OnNewDocument(ctx, t.Script())
}

// Script is the tap as a script to run before each document's own.
func (t Tap) Script() string {
	if t.Hosts == nil {
		t.Hosts = []string{}
	}
	if t.Headers == nil {
		t.Headers = []string{}
	}
	for i := range t.Rules {
		if t.Rules[i].Key == nil {
			t.Rules[i].Key = []string{}
		}
		if t.Rules[i].Fold == nil {
			t.Rules[i].Fold = []string{}
		}
		if t.Rules[i].Default == nil {
			t.Rules[i].Default = map[string]any{}
		}
	}
	cfg, _ := json.Marshal(t)
	return `(() => {
	const cfg = ` + string(cfg) + `;
	if (globalThis[cfg.name]) return;
	const pb = globalThis[cfg.name] = {headers: {}, origins: [], answers: cfg.rules.map(() => new Map()), last: new Map(), waiters: new Map(), failures: []};
	const failed = (what) => (e) => { pb.failures = [...pb.failures, what + ": " + e].slice(-8); };
	const parse = (url) => { try { return new URL(url, location.href); } catch { return null; } };
	const ours = (u) => !!u && cfg.hosts.some((h) => u.hostname === h || u.hostname.endsWith("." + h));
	const ruled = (u) => cfg.rules.some((r) => u.pathname.includes(r.path));
	const headerList = (h) => {
		if (!h) return [];
		if (typeof Headers !== "undefined" && h instanceof Headers) return [...h.entries()];
		if (Array.isArray(h)) return h.map((p) => [String(p[0]).toLowerCase(), String(p[1])]);
		return Object.keys(h).map((k) => [k.toLowerCase(), String(h[k])]);
	};
	const note = (u, headers) => {
		let sent = false;
		for (const [k, v] of headers) if (v && cfg.headers.includes(k)) { pb.headers[k] = v; sent = true; }
		if (sent) pb.origins = [u.origin, ...pb.origins.filter((o) => o !== u.origin)].slice(0, 16);
	};
	const operation = (u, body) => {
		try {
			let op, vars;
			if (typeof body === "string" && body) { const j = JSON.parse(body); op = j.operationName; vars = j.variables; }
			else { op = u.searchParams.get("operationName"); const v = u.searchParams.get("variables"); vars = v ? JSON.parse(v) : null; }
			return typeof op === "string" && op ? {op, vars: vars || {}} : null;
		} catch { return null; }
	};
	const ruleFor = (op, u) => {
		const fits = (r) => !u || u.pathname.includes(r.path);
		const i = cfg.rules.findIndex((r) => r.op === op && fits(r));
		return i >= 0 ? i : cfg.rules.findIndex((r) => !r.op && fits(r));
	};
	const keyOf = (i, op, vars) => {
		const r = cfg.rules[i];
		return JSON.stringify([op, ...r.key.map((k) => {
			let v = vars ? vars[k] : undefined;
			if (v === undefined && k in r.default) v = r.default[k];
			if (typeof v === "string" && r.fold.includes(k)) v = v.trim().toLowerCase();
			return v === undefined ? null : v;
		})]);
	};
	const keep = (u, o, status, body) => {
		const i = ruleFor(o.op, u);
		if (i < 0) return;
		const m = pb.answers[i], key = keyOf(i, o.op, o.vars), a = {status, body};
		m.delete(key);
		m.set(key, a);
        if (pb.onAnswer) pb.onAnswer(o.op, o.vars, a);
		while (m.size > cfg.rules[i].kept) m.delete(m.keys().next().value);
		const w = pb.waiters.get(i + key);
		pb.waiters.delete(i + key);
		if (w) w.forEach((f) => f(a));
	};
	const remember = (u, o, q) => {
		const headers = {};
		for (const [k, v] of q.headers) headers[k] = v;
		pb.last.set(o.op, {url: u.href, method: q.method, headers, body: q.body, credentials: q.credentials});
	};
	pb.forgetPages = (ops, vars) => {
  for (const op of ops) {
   const i = ruleFor(op);
   if (i < 0) continue;
   const offset = cfg.rules[i].key.indexOf("offset");
   const wanted = JSON.parse(keyOf(i, op, vars));
   for (const key of pb.answers[i].keys()) {
    const candidate = JSON.parse(key);
    if (wanted.every((v, j) => (offset >= 0 && j === offset + 1) || v === candidate[j])) pb.answers[i].delete(key);
   }
  }
 };
 pb.answer = (op, vars) => {
		const i = ruleFor(op);
		return i < 0 ? null : pb.answers[i].get(keyOf(i, op, vars)) || null;
	};
	pb.wait = (op, vars, ms) => {
		const now = pb.answer(op, vars), i = ruleFor(op);
		if (now || i < 0 || ms <= 0) return Promise.resolve(now);
		const key = i + keyOf(i, op, vars);
		return new Promise((resolve) => {
			const done = (a) => { clearTimeout(timer); resolve(a); };
			const timer = setTimeout(() => {
				const w = pb.waiters.get(key) || [];
				pb.waiters.set(key, w.filter((f) => f !== done));
				resolve(null);
			}, ms);
			pb.waiters.set(key, [...(pb.waiters.get(key) || []), done]);
		});
	};
	pb.replay = async (op, vars) => {
		const q = pb.last.get(op);
		if (!q) return null;
		const u = new URL(q.url);
		let body = q.body;
		if (body) {
			const j = JSON.parse(body);
			j.variables = Object.assign({}, j.variables, vars);
			body = JSON.stringify(j);
		} else {
			const v = u.searchParams.get("variables");
			u.searchParams.set("variables", JSON.stringify(Object.assign(v ? JSON.parse(v) : {}, vars)));
		}
		const headers = Object.assign({}, q.headers);
		for (const k of cfg.headers) if (pb.headers[k] && headers[k] !== undefined) headers[k] = pb.headers[k];
		const init = {method: q.method, headers, credentials: q.credentials};
		if (q.method !== "GET" && q.method !== "HEAD") init.body = body;
		const res = await globalThis.fetch(u.href, init);
		return {status: res.status, body: await res.text()};
	};
	const fetch0 = globalThis.fetch;
	globalThis.fetch = function (input, init) {
		const req = typeof Request !== "undefined" && input instanceof Request ? input : null;
		const u = parse(req ? req.url : String(input));
		if (!ours(u)) return fetch0.apply(globalThis, arguments);
		const headers = [...headerList(req && req.headers), ...headerList(init && init.headers)];
		note(u, headers);
		if (!ruled(u)) return fetch0.apply(globalThis, arguments);
		const q = {method: String((init && init.method) || (req && req.method) || "GET").toUpperCase(), headers,
			credentials: (init && init.credentials) || (req && req.credentials) || "same-origin"};
		// The body is read from a copy made before the page's fetch uses it.
		const body = init && init.body != null ? Promise.resolve(typeof init.body === "string" ? init.body : null)
			: req ? req.clone().text().catch((e) => { failed("reading a request's body")(e); return null; }) : Promise.resolve(null);
        // A player action may name an ambiguous menu entry. Let the
        // adapter verify the actual operation before the page sends it.
        const permit = pb.permitOperation;
        const send = () => fetch0.apply(globalThis, arguments);
        const sent = permit ? body.then(raw => {
            const op = operation(u, raw);
            if (op && !permit(op.op, op.vars)) throw new DOMException("Selection changed", "AbortError");
            return send();
        }) : send();
		return sent.then((res) => {
			const copy = res.clone();
			body.then((b) => {
				const o = operation(u, b);
				if (!o) { if (copy.body) copy.body.cancel(); return; }
				q.body = b;
				remember(u, o, q);
				if (ruleFor(o.op, u) >= 0) copy.text().then((t) => keep(u, o, res.status, t), failed("reading the answer to " + o.op));
				else if (copy.body) copy.body.cancel();
			});
			return res;
		});
	};
	const X = XMLHttpRequest.prototype, open0 = X.open, header0 = X.setRequestHeader, send0 = X.send;
	X.open = function (method, url) {
		this.__pbRequest = {method: String(method).toUpperCase(), url: String(url), headers: []};
		return open0.apply(this, arguments);
	};
	X.setRequestHeader = function (name, value) {
		if (this.__pbRequest) this.__pbRequest.headers.push([String(name).toLowerCase(), String(value)]);
		return header0.apply(this, arguments);
	};
	X.send = function (body) {
		const q = this.__pbRequest, u = q && parse(q.url);
		if (ours(u)) {
			note(u, q.headers);
			const b = typeof body === "string" ? body : null, o = ruled(u) && operation(u, b);
			if (o) {
                if (pb.permitOperation && !pb.permitOperation(o.op,o.vars)) throw new DOMException("Selection changed","AbortError");
				q.body = b;
				q.credentials = this.withCredentials ? "include" : "same-origin";
				remember(u, o, q);
				if (ruleFor(o.op, u) >= 0) this.addEventListener("load", () => {
					try { keep(u, o, this.status, this.responseType === "json" ? JSON.stringify(this.response) : this.responseText); } catch {}
				});
			}
		}
		return send0.apply(this, arguments);
	};
})()`
}

// Answer returns the page's last answer to operation op for vars (only the
// rule's Key variables matter), waiting up to wait for one to arrive. ok is
// false when none did.
func (t Tap) Answer(ctx context.Context, b *Browser, op string, vars map[string]any, wait time.Duration) (a Answer, ok bool, err error) {
	var got *Answer
	if err := b.Eval(ctx, t.call("wait", op, vars, wait.Milliseconds()), &got); err != nil || got == nil {
		return Answer{}, false, err
	}
	return *got, true, nil
}

// Replay sends operation op's last request again from the page, with vars
// in place of those variables and the latest value of each recorded header.
// Its answer is kept like the page's own.
func (t Tap) Replay(ctx context.Context, b *Browser, op string, vars map[string]any) (Answer, error) {
	var got *Answer
	if err := b.Eval(ctx, t.call("replay", op, vars), &got); err != nil {
		return Answer{}, err
	}
	if got == nil {
		return Answer{}, ErrNoRequest
	}
	return *got, nil
}

// Sent returns what the page last sent to the tap's hosts.
func (t Tap) Sent(ctx context.Context, b *Browser) (Sent, error) {
	var s Sent
	name, _ := json.Marshal(t.Name)
	err := b.Eval(ctx, `(() => { const pb = globalThis[`+string(name)+`]; return pb ? {headers: pb.headers, origins: pb.origins, failures: pb.failures} : {headers: {}, origins: [], failures: []}; })()`, &s)
	return s, err
}

// call is a script calling the tap's method fn with args, or answering null
// when the page has no tap.
func (t Tap) call(fn string, args ...any) string {
	name, _ := json.Marshal(t.Name)
	expr := `(() => { const pb = globalThis[` + string(name) + `]; return pb ? pb.` + fn + `(`
	for i, a := range args {
		if m, ok := a.(map[string]any); ok && m == nil {
			a = map[string]any{}
		}
		j, _ := json.Marshal(a)
		if i > 0 {
			expr += ", "
		}
		expr += string(j)
	}
	return expr + `) : null; })()`
}
