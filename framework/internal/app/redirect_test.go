package app_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitsunium/sdk/framework/internal/app"
	"github.com/kitsunium/sdk/framework/model"
	"github.com/kitsunium/sdk/pkg/v1/data/sql"
	"github.com/kitsunium/sdk/pkg/v1/errs"
)

const (
	// redirectCanary stands for what a sign-in puts in an address — a state,
	// a nonce, a code —: it is searched for in everything the app writes.
	redirectCanary = "canary-state-7f3a"
	// gateQueuedID is the queued command's node.
	gateQueuedID = "gate/command/later"
)

// GateInput is an address given to a handler of the gate.
type GateInput struct {
	To string `json:"to" app:"secret"`
}

// Gate is a product whose endpoints send a browser elsewhere.
var Gate = app.NewService("gate", "Sends browsers elsewhere, for the redirects' tests.")

var (
	// gateHeld holds the goroutine a handler left running; gateLate is what
	// a redirect asked for after the answer returned.
	gateHeld = make(chan struct{})
	gateLate = make(chan error, 1)
	// gateInner is an endpoint others call in process.
	gateInner = Gate.Endpoint("GET /inner", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
		return app.EmptyValue{}, app.Redirect(ctx, "/from-inner")
	}, app.Name("inner"))
	_ = Gate.Command("later", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
		err := app.Redirect(ctx, "/later")
		gateLate <- err
		return app.EmptyValue{}, err
	}, app.Queued()).Expose("POST /later", app.Anyone())
	_ = Gate.Endpoint("POST /local", func(ctx context.Context, in GateInput) (app.EmptyValue, error) {
		return app.EmptyValue{}, app.Redirect(ctx, in.To)
	}, app.Name("local"))
	_ = Gate.Endpoint("POST /external", func(ctx context.Context, in GateInput) (app.EmptyValue, error) {
		return app.EmptyValue{}, app.RedirectExternal(ctx, in.To)
	}, app.Name("external"))
	_ = Gate.Endpoint("GET /leave", leave, app.Name("leave-get"))
	_ = Gate.Endpoint("PUT /leave", leave, app.Name("leave-put"))
	_ = Gate.Endpoint("DELETE /leave", leave, app.Name("leave-delete"))
	_ = Gate.Endpoint("GET /fails", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
		app.SetCookie(ctx, &http.Cookie{Name: "seen", Value: "yes"})
		if err := app.Redirect(ctx, "/ok?state="+redirectCanary); err != nil {
			return app.EmptyValue{}, err
		}
		return app.EmptyValue{}, app.Conflict("already signed in")
	}, app.Name("fails"))
	_ = Gate.Endpoint("GET /twice", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
		if err := app.Redirect(ctx, "/first"); err != nil {
			return app.EmptyValue{}, err
		}
		if err := app.RedirectExternal(ctx, "https://second.example/"); err != nil {
			return app.EmptyValue{}, err
		}
		// A refused redirect changes nothing.
		if err := app.Redirect(ctx, "//third.example"); err == nil {
			return app.EmptyValue{}, app.Conflict("the third was accepted")
		}
		if err := app.RedirectExternal(ctx, "https://fourth.example:99999/"); err == nil {
			return app.EmptyValue{}, app.Conflict("the fourth was accepted")
		}
		return app.EmptyValue{}, nil
	}, app.Name("twice"))
	_ = Gate.Endpoint("GET /json", func(ctx context.Context, _ app.EmptyValue) (GateInput, error) {
		return GateInput{To: "body"}, app.Redirect(ctx, "/x?state="+redirectCanary)
	}, app.Name("json"))
	_ = Gate.Endpoint("GET /outer", func(ctx context.Context, _ app.EmptyValue) (GateInput, error) {
		_, err := gateInner.Call(ctx, app.EmptyValue{})
		return GateInput{To: "outer"}, err
	}, app.Name("outer"))
	_ = Gate.Endpoint("GET /outer-empty", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
		return gateInner.Call(ctx, app.EmptyValue{})
	}, app.Name("outer-empty"))
	_ = Gate.Endpoint("GET /slow", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
		if err := app.Redirect(ctx, "/early"); err != nil {
			return app.EmptyValue{}, err
		}
		<-ctx.Done()
		return app.EmptyValue{}, ctx.Err()
	}, app.Name("slow"), app.Timeout(20*time.Millisecond))
	_ = Gate.Endpoint("GET /late", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
		go func() {
			<-gateHeld
			gateLate <- app.Redirect(ctx, "/late")
		}()
		return app.EmptyValue{}, nil
	}, app.Name("late"))
	_ = Gate.Endpoint("GET /racing", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
		go func() { gateLate <- app.Redirect(ctx, "/raced") }()
		return app.EmptyValue{}, nil
	}, app.Name("racing"))
	_ = Gate.Query("find", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
		return app.EmptyValue{}, app.Redirect(ctx, "/found")
	}).Expose("GET /find", app.Anyone())
	_ = Gate.Command("enter", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
		return app.EmptyValue{}, app.Redirect(ctx, "/entered")
	}).Expose("POST /enter", app.Anyone())
	_ = Gate.Command("guarded", func(context.Context, app.EmptyValue) (app.EmptyValue, error) {
		return app.EmptyValue{}, nil
	}).Authorize(func(ctx context.Context, _ app.EmptyValue) error {
		return app.Redirect(ctx, "/from-rule")
	}).Expose("POST /guarded")
)

// leave sends the browser to another site, a cookie with it.
func leave(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
	app.SetCookie(ctx, &http.Cookie{Name: "signin", Value: "pending"})
	return app.EmptyValue{}, app.RedirectExternal(ctx, "https://login.example/authorize?state="+redirectCanary)
}

// startGate runs the gate in env, its log in the returned buffer.
func startGate(t *testing.T, env string) (*app.App, *lockedBuffer) {
	t.Helper()
	return startService(t, Gate, env)
}

// startService runs svc alone in env, its log in the returned buffer.
func startService(t *testing.T, svc *app.Service, env string) (*app.App, *lockedBuffer) {
	t.Helper()
	logs := &lockedBuffer{}
	a := app.NewApp("gate", svc).With(app.InMemory(), app.Listen("127.0.0.1:0"), app.Env(env), app.Analyze(false), app.Logs(logs))
	if err := a.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := a.Stop(ctx); err != nil {
			t.Errorf("stop: %v", err)
		}
	})
	return a, logs
}

// ask sends one request, its body JSON, and follows no redirect.
func ask(t *testing.T, a *app.App, route, body string) response {
	t.Helper()
	method, path, _ := strings.Cut(route, " ")
	req, err := http.NewRequestWithContext(t.Context(), method, a.URL()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response{status: resp.StatusCode, header: resp.Header, body: raw}
}

// sendTo asks route to redirect to an address.
func sendTo(t *testing.T, a *app.App, route, to string) response {
	t.Helper()
	body, err := json.Marshal(map[string]string{"to": to})
	if err != nil {
		t.Fatal(err)
	}
	return ask(t, a, route, string(body))
}

// expectRedirect checks a 303 to location, without a body and not stored.
func expectRedirect(t *testing.T, r *response, location string) {
	t.Helper()
	if r.status != http.StatusSeeOther || r.header.Get("Location") != location || len(r.body) != 0 {
		t.Errorf("answered %d to %q with %q, want 303 to %q without a body", r.status, r.header.Get("Location"), r.body, location)
	}
	if r.header.Get("Cache-Control") != "no-store" || r.header.Get("X-Content-Type-Options") != "nosniff" || r.header.Get("Content-Type") != "" {
		t.Errorf("headers %v", r.header)
	}
}

func TestARedirectStaysOnThisSite(t *testing.T) {
	a, logs := startGate(t, app.EnvProduction)
	for _, to := range []string{"/", "/home", "/a/b?next=%2Fc&x=1#part", "/a//b", "/%2F%2Fhost.example", "/caf%C3%A9"} {
		t.Run("accepted "+to, func(t *testing.T) {
			r := sendTo(t, a, "POST /local", to)
			expectRedirect(t, &r, to)
		})
	}
	for _, c := range []struct{ name, to string }{
		{"empty", ""},
		{"relative", "planted"},
		{"query only", "?planted=1"},
		{"two slashes", "//planted.example/"},
		{"slash backslash", `/\planted.example`},
		{"backslash slash", `\/planted.example`},
		{"a backslash further", `/a\planted.example`},
		{"tab between slashes", "/\t/planted.example"},
		{"line feed between slashes", "/\n/planted.example"},
		{"carriage return", "/a\r/planted.example"},
		{"nul", "/a\x00planted.example"},
		{"leading space", " //planted.example"},
		{"space", "/a planted.example"},
		{"scheme", "https://planted.example/"},
		{"scheme without slashes", "https:planted.example"},
		{"another scheme", "javascript:planted.example"},
		{"not ASCII", "/é-planted.example"},
		{"an escape that is not one", "/%zz-planted.example"},
	} {
		t.Run("refused "+c.name, func(t *testing.T) {
			r := sendTo(t, a, "POST /local", c.to)
			if r.status != http.StatusBadRequest || r.header.Get("Location") != "" {
				t.Fatalf("%q answered %d to %q: %s", c.to, r.status, r.header.Get("Location"), r.body)
			}
			if r.errorCode(t) != "invalid_argument" || strings.Contains(string(r.body), "planted") {
				t.Errorf("the refusal: %s", r.body)
			}
		})
	}
	if strings.Contains(logs.String(), "planted") {
		t.Errorf("the log quotes a refused path:\n%s", logs.String())
	}
}

func TestARedirectElsewhereIsSecure(t *testing.T) {
	a, logs := startGate(t, app.EnvProduction)
	for _, to := range []string{
		"https://login.example/authorize?a=1&b=%20", "https://login.example", "https://[2001:db8::1]:8443/x",
		"http://127.0.0.1:8080/cb", "http://[::1]:8080/cb", "http://localhost/cb",
		"https://login.example:8443/cb", "https://login.example:65535/cb", "https://login.example:/cb",
	} {
		t.Run("accepted "+to, func(t *testing.T) {
			r := sendTo(t, a, "POST /external", to)
			expectRedirect(t, &r, to)
		})
	}
	for _, c := range []struct{ name, to string }{
		{"empty", ""},
		{"a path", "/planted"},
		{"no scheme", "//planted.example/"},
		{"http", "http://planted.example/"},
		{"a name like localhost", "http://localhost.planted.example/"},
		{"another scheme", "ftp://planted.example/"},
		{"a script", "javascript:alert('planted')"},
		{"no slashes", "https:planted.example"},
		{"no host", "https:///planted.example"},
		{"a port alone", "https://:443/planted"},
		{"the first port past the last", "https://planted.example:65536/cb"},
		{"a port no browser opens", "https://planted.example:99999/cb"},
		{"such a port on this machine", "http://localhost:99999/planted"},
		{"a user", "https://user@planted.example/"},
		{"a user and its password", "https://user:planted@login.example/"},
		{"an empty user", "https://@planted.example/"},
		{"a backslash", `https://login.example/\planted.example/`},
		{"a tab", "https://login.example/\tplanted"},
		{"a line feed", "https://login.example/\nplanted"},
		{"a space", "https://login.example/ planted"},
		{"leading space", " https://planted.example/"},
		{"not ASCII", "https://é.planted.example/"},
	} {
		t.Run("refused "+c.name, func(t *testing.T) {
			r := sendTo(t, a, "POST /external", c.to)
			if r.status != http.StatusInternalServerError || r.header.Get("Location") != "" {
				t.Errorf("%q answered %d to %q: %s", c.to, r.status, r.header.Get("Location"), r.body)
			}
		})
	}
	if out := logs.String(); strings.Contains(out, "planted") || !strings.Contains(out, "REDIRECT_ADDRESS") {
		t.Errorf("the log quotes a refused address, or does not say why it was refused:\n%s", out)
	}
}

// 303 whatever the method, the cookies with it.
func TestARedirectIsASeeOtherWithItsCookies(t *testing.T) {
	a, _ := startGate(t, app.EnvProduction)
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		r := ask(t, a, method+" /leave", "")
		expectRedirect(t, &r, "https://login.example/authorize?state="+redirectCanary)
		if c := r.header.Get("Set-Cookie"); !strings.HasPrefix(c, "signin=pending;") || !strings.Contains(c, "HttpOnly") {
			t.Errorf("%s: cookie %q", method, c)
		}
	}
}

func TestAnErrorWinsOverTheRedirect(t *testing.T) {
	a, _ := startGate(t, app.EnvProduction)
	r := ask(t, a, "GET /fails", "")
	if r.status != http.StatusConflict || r.header.Get("Location") != "" {
		t.Errorf("answered %d to %q: %s", r.status, r.header.Get("Location"), r.body)
	}
	if !strings.HasPrefix(r.header.Get("Set-Cookie"), "seen=yes;") {
		t.Errorf("the cookie set before the error is lost: %v", r.header)
	}
}

func TestTheLastRedirectAcceptedWins(t *testing.T) {
	a, _ := startGate(t, app.EnvProduction)
	r := ask(t, a, "GET /twice", "")
	expectRedirect(t, &r, "https://second.example/")
}

// An endpoint that declares a JSON response never answers without one: what
// the graph says of it stays true.
func TestAnEndpointWithAResponseDoesNotRedirect(t *testing.T) {
	a, logs := startGate(t, app.EnvProduction)
	r := ask(t, a, "GET /json", "")
	if r.status != http.StatusInternalServerError || r.header.Get("Location") != "" {
		t.Errorf("answered %d to %q: %s", r.status, r.header.Get("Location"), r.body)
	}
	if !strings.Contains(logs.String(), "REDIRECT_RESPONSE") {
		t.Errorf("the log does not say why:\n%s", logs.String())
	}
	g := a.Graph()
	for _, n := range g.Nodes {
		if n.Kind != model.KindEndpoint {
			continue
		}
		promises := slices.Contains([]string{"json", "outer"}, n.Name)
		if (n.Endpoint.Response != nil) != promises {
			t.Errorf("%s describes its response as %+v", n.ID, n.Endpoint.Response)
		}
		raw, err := json.Marshal(n.Endpoint)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"response"`) != promises {
			t.Errorf("%s is written as %s", n.ID, raw)
		}
	}
}

// An operation called in process has no response of its own: its redirect is
// dropped, outside a request and inside one alike.
func TestARedirectInProcessIsDropped(t *testing.T) {
	a, _ := startGate(t, app.EnvProduction)
	if _, err := gateInner.Call(t.Context(), app.EmptyValue{}); err != nil {
		t.Errorf("the call: %v", err)
	}
	if err := app.Redirect(t.Context(), "/x"); err != nil {
		t.Errorf("outside an app: %v", err)
	}
	if err := app.Redirect(t.Context(), "//x"); !errs.HasCode(err, app.CodeRedirectRefused) {
		t.Errorf("a path of another site, outside an app: %v", err)
	}
	for path, status := range map[string]int{"/outer": http.StatusOK, "/outer-empty": http.StatusNoContent} {
		if r := ask(t, a, "GET "+path, ""); r.status != status || r.header.Get("Location") != "" {
			t.Errorf("%s answered %d to %q: %s", path, r.status, r.header.Get("Location"), r.body)
		}
	}
	r := ask(t, a, "GET /inner", "")
	expectRedirect(t, &r, "/from-inner")
}

// AgainInput says what a run of an operation that calls itself does: where it
// redirects first, "" for nowhere, and whether it then calls itself, to run
// with Then.
type AgainInput struct {
	To    string `json:"-" query:"to"`
	Again bool   `json:"-" query:"again"`
	Then  string `json:"-" query:"then"`
}

// again runs in: its redirect, then the call of itself, by call.
func again(ctx context.Context, in AgainInput, call func(context.Context, AgainInput) (app.EmptyValue, error)) (app.EmptyValue, error) {
	if in.To != "" {
		if err := app.Redirect(ctx, in.To); err != nil {
			return app.EmptyValue{}, err
		}
	}
	if !in.Again {
		return app.EmptyValue{}, nil
	}
	return call(ctx, AgainInput{To: in.Then})
}

// The response belongs to the run the request is for, not to its node: an
// operation that calls itself in process, whatever is between the two, keeps
// its redirect, and the inner run's is dropped.
func TestAnOperationThatCallsItselfKeepsItsRedirect(t *testing.T) {
	svc := app.NewService("again", "Operations that call themselves.")
	var direct, relayed, relay *app.EndpointService[AgainInput, app.EmptyValue]
	direct = svc.Endpoint("GET /direct", func(ctx context.Context, in AgainInput) (app.EmptyValue, error) {
		return again(ctx, in, direct.Call)
	}, app.Name("direct"))
	relayed = svc.Endpoint("GET /relayed", func(ctx context.Context, in AgainInput) (app.EmptyValue, error) {
		return again(ctx, in, relay.Call)
	}, app.Name("relayed"))
	relay = svc.Endpoint("GET /relay", func(ctx context.Context, in AgainInput) (app.EmptyValue, error) {
		return relayed.Call(ctx, in)
	}, app.Name("relay"))
	var command *app.Command[AgainInput, app.EmptyValue]
	command = svc.Command("command", func(ctx context.Context, in AgainInput) (app.EmptyValue, error) {
		return again(ctx, in, command.Dispatch)
	}).Expose("POST /command", app.Anyone())
	var query *app.Query[AgainInput, app.EmptyValue]
	query = svc.Query("query", func(ctx context.Context, in AgainInput) (app.EmptyValue, error) {
		return again(ctx, in, query.Ask)
	}).Expose("GET /query", app.Anyone())
	a, _ := startService(t, svc, app.EnvProduction)
	for _, route := range []string{"GET /direct", "GET /relayed", "POST /command", "GET /query"} {
		for _, c := range []struct{ name, query, location string }{
			{"the inner run does not redirect", "?to=/own&again=true", "/own"},
			{"the inner run redirects", "?to=/own&again=true&then=/inner", "/own"},
			{"only the inner run redirects", "?again=true&then=/inner", ""},
		} {
			t.Run(route+" "+c.name, func(t *testing.T) {
				r := ask(t, a, route+c.query, "")
				if c.location != "" {
					expectRedirect(t, &r, c.location)
				} else if r.status != http.StatusNoContent || r.header.Get("Location") != "" {
					t.Errorf("answered %d to %q: %s", r.status, r.header.Get("Location"), r.body)
				}
			})
		}
	}
}

// A run its transaction rolled back leaves nothing to the next one: neither
// the redirect it asked for, nor the one a goroutine it left running asks for
// while the next one runs, or once the request is answered.
func TestARolledBackRunDoesNotRedirect(t *testing.T) {
	for _, c := range []struct{ name, second string }{
		{"the second run does not redirect", ""},
		{"the second run redirects", "/second"},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := app.NewFakeDB(sql.DialectPostgres)
			svc := app.NewService("moves", "A command whose first commit the database refuses.")
			var books ledger
			runs, stray, strayed := 0, make(chan struct{}), make(chan error)
			svc.Command("move", func(ctx context.Context, _ app.EmptyValue) (app.EmptyValue, error) {
				if err := books.entries.Insert(ctx, entry{ID: "moved"}); err != nil {
					return app.EmptyValue{}, err
				}
				if runs++; runs == 1 {
					go func() {
						for range stray {
							strayed <- app.Redirect(ctx, "/stray")
						}
					}()
					return app.EmptyValue{}, app.Redirect(ctx, "/first")
				}
				if c.second != "" {
					if err := app.Redirect(ctx, c.second); err != nil {
						return app.EmptyValue{}, err
					}
				}
				stray <- struct{}{}
				return app.EmptyValue{}, <-strayed
			}).Expose("POST /move", app.Anyone())
			l, a := retriedLedger(t, db, svc)
			books = l
			db.FailCommits(serializationFailure{})
			r := ask(t, a, "POST /move", "{}")
			stray <- struct{}{}
			if err := <-strayed; err != nil {
				t.Errorf("the redirect after the answer: %v", err)
			}
			close(stray)
			if _, err := l.entries.Get(t.Context(), "moved"); err != nil || runs != 2 {
				t.Fatalf("the command ran %d times, its write %v, want the second run's commit", runs, err)
			}
			if c.second != "" {
				expectRedirect(t, &r, c.second)
			} else if r.status != http.StatusNoContent || r.header.Get("Location") != "" {
				t.Errorf("answered %d to %q: %s", r.status, r.header.Get("Location"), r.body)
			}
		})
	}
}

// An exposed query redirects as an endpoint does.
func TestAnExposedQueryRedirects(t *testing.T) {
	a, _ := startGate(t, app.EnvProduction)
	r := ask(t, a, "GET /find", "")
	expectRedirect(t, &r, "/found")
}

// A command's exposure redirects as an endpoint does; its rule, which only
// refuses, leaves nothing behind.
func TestAnExposedCommandRedirects(t *testing.T) {
	a, _ := startGate(t, app.EnvProduction)
	r := ask(t, a, "POST /enter", "{}")
	expectRedirect(t, &r, "/entered")
	if r := ask(t, a, "POST /guarded", "{}"); r.status != http.StatusNoContent || r.header.Get("Location") != "" {
		t.Errorf("a rule's redirect answered %d to %q: %s", r.status, r.header.Get("Location"), r.body)
	}
}

// A queued command is answered 202 before it runs: its redirect is refused,
// and its message dead-lettered at once, since no retry can help.
func TestAQueuedCommandCannotRedirect(t *testing.T) {
	a, _ := startGate(t, app.EnvProduction)
	if r := ask(t, a, "POST /later", "{}"); r.status != http.StatusAccepted || r.header.Get("Location") != "" {
		t.Errorf("answered %d to %q: %s", r.status, r.header.Get("Location"), r.body)
	}
	if reason, _ := errs.ReasonOf(<-gateLate); reason != "REDIRECT_QUEUED" {
		t.Errorf("the handler was refused for %q", reason)
	}
	eventually(t, "the refusal dead-lettered", func() bool {
		dead := a.Graph().Node(gateQueuedID).Command.DeadLetters
		return dead != nil && *dead == 1
	})
}

// A handler its timeout ends answers 504, whatever it asked for before.
func TestATimeoutWinsOverTheRedirect(t *testing.T) {
	a, _ := startGate(t, app.EnvProduction)
	if r := ask(t, a, "GET /slow", ""); r.status != http.StatusGatewayTimeout || r.header.Get("Location") != "" {
		t.Errorf("answered %d to %q: %s", r.status, r.header.Get("Location"), r.body)
	}
}

// A redirect asked for by a goroutine the handler left running either makes
// the answer or is dropped, never half of one: it is kept under the lock of
// the cookies, which the race detector sees held.
func TestALateRedirectIsDropped(t *testing.T) {
	a, _ := startGate(t, app.EnvProduction)
	r := ask(t, a, "GET /late", "")
	gateHeld <- struct{}{}
	if err := <-gateLate; err != nil || r.status != http.StatusNoContent || r.header.Get("Location") != "" {
		t.Errorf("answered %d to %q, the late redirect %v", r.status, r.header.Get("Location"), err)
	}
	for range 50 {
		r := ask(t, a, "GET /racing", "")
		if err := <-gateLate; err != nil {
			t.Fatalf("the racing redirect: %v", err)
		}
		if to := r.header.Get("Location"); (r.status != http.StatusNoContent || to != "") && (r.status != http.StatusSeeOther || to != "/raced") {
			t.Fatalf("answered %d to %q", r.status, to)
		}
	}
}

// The address carries a state, a nonce or a code: nothing the app writes
// names it, in production or in dev.
func TestTheAddressOfARedirectIsWrittenNowhere(t *testing.T) {
	for _, env := range []string{app.EnvProduction, app.EnvDev} {
		t.Run(env, func(t *testing.T) {
			t.Setenv("GATE_ACCESS_LOG", "all")
			a, logs := startGate(t, env)
			for _, route := range []string{"GET /leave", "GET /fails", "GET /json"} {
				ask(t, a, route, "")
			}
			sendTo(t, a, "POST /external", "https://login.example/?state="+redirectCanary)
			eventually(t, "the access records", func() bool { return strings.Count(logs.String(), "route") >= 4 })
			written := logs.String()
			if !strings.Contains(written, "/leave") || !strings.Contains(written, "303") {
				t.Errorf("no access record of the redirect:\n%s", written)
			}
			if env == app.EnvDev {
				traces := string(ask(t, a, "GET /_app/api/traces", "").body)
				if !strings.Contains(traces, "gate/endpoint/leave-get") || !strings.Contains(traces, `"303"`) {
					t.Errorf("no span of the redirect: %s", traces)
				}
				written += traces
				for _, path := range []string{"/_app/api/graph", "/_app/api/logs"} {
					written += string(ask(t, a, "GET "+path, "").body)
				}
			}
			if strings.Contains(written, redirectCanary) || strings.Contains(written, "login.example") {
				t.Errorf("the address was written:\n%s", written)
			}
		})
	}
}
