package app_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kitsunium/sdk/framework/internal/app"
	"github.com/kitsunium/sdk/pkg/v1/clock"
)

// parcel is a request whose one field comes in its body.
type parcel struct {
	Note string `json:"note" validate:"required"`
}

// parcelBody is a body every endpoint here accepts.
const parcelBody string = `{"note":"fragile"}`

// tooSlow is a rate no test waits for: what a bucket holds is its burst.
const tooSlow float64 = 1e-6

// countedBody is a request body that counts what is read from it.
type countedBody struct {
	r io.Reader
	n int
}

// Read reads and counts.
func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n += n
	return n, err
}

// Close closes nothing.
func (b *countedBody) Close() error { return nil }

// take answers every parcel.
func take(context.Context, parcel) (app.EmptyValue, error) { return app.EmptyValue{}, nil }

// send runs one request through a's handler, its body counted: the status it
// was answered, and the bytes read.
func send(t *testing.T, a *app.App, path, body string, headers ...string) (status, read int) {
	t.Helper()
	counted := &countedBody{r: strings.NewReader(body)}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, a.URL()+path, counted)
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	return w.Code, counted.n
}

// dial opens a connection to a and writes the head of a request that
// announces a body, then sent of it.
func dial(t *testing.T, a *app.App, path, body, sent string) net.Conn {
	t.Helper()
	host := strings.TrimPrefix(a.URL(), "http://")
	c, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	head := "POST " + path + " HTTP/1.1\r\nHost: " + host + "\r\nContent-Type: application/json\r\nContent-Length: " +
		strconv.Itoa(len(body)) + "\r\n\r\n"
	if _, err := io.WriteString(c, head+sent); err != nil {
		t.Fatal(err)
	}
	return c
}

// answerOn reads the answer that comes on c.
func answerOn(t *testing.T, c net.Conn) *http.Response {
	t.Helper()
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// Whatever refuses a request without its body refuses it before a byte of
// the body is read, and the handler never runs; the request admitted before
// it is read and answered as ever.
func TestARefusedRequestLeavesItsBodyUnread(t *testing.T) {
	refuse := func(context.Context, http.Header) error { return app.Forbidden("no") }
	for _, tc := range []struct {
		name     string
		admitted int
		refused  int
		opts     []app.EndpointConfigurer
	}{
		{"the rate limit", 1, http.StatusTooManyRequests, []app.EndpointConfigurer{app.RateLimit(tooSlow, 1)}},
		{"the rate limit per client", 1, http.StatusTooManyRequests, []app.EndpointConfigurer{app.RateLimitPerClient(tooSlow, 1)}},
		{"a check of the headers", 0, http.StatusForbidden, []app.EndpointConfigurer{app.CheckHeaders(refuse)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := 0
			s := app.NewService("post", "Parcels.")
			s.Endpoint("POST /parcels", func(context.Context, parcel) (app.EmptyValue, error) {
				runs++
				return app.EmptyValue{}, nil
			}, append(tc.opts, app.Name("take"))...)
			a, err := startPolicies(t, []*app.Service{s})
			if err != nil {
				t.Fatal(err)
			}
			for range tc.admitted {
				if status, read := send(t, a, "/parcels", parcelBody); status != http.StatusNoContent || read != len(parcelBody) {
					t.Fatalf("an admitted request: %d, %d bytes read", status, read)
				}
			}
			if status, read := send(t, a, "/parcels", parcelBody); status != tc.refused || read != 0 {
				t.Errorf("a refused request: %d, %d bytes read; want %d and none", status, read, tc.refused)
			}
			if runs != tc.admitted {
				t.Errorf("the handler ran %d times, want %d", runs, tc.admitted)
			}
		})
	}
}

// A full bulkhead refuses before the body too.
func TestAFullBulkheadLeavesTheBodyUnread(t *testing.T) {
	entered, leave := make(chan struct{}), make(chan struct{})
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels", func(context.Context, parcel) (app.EmptyValue, error) {
		entered <- struct{}{}
		<-leave
		return app.EmptyValue{}, nil
	}, app.Name("take"), app.Bulkhead(1))
	a, err := startPolicies(t, []*app.Service{s})
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan int, 1)
	go func() {
		status, _ := send(t, a, "/parcels", parcelBody)
		first <- status
	}()
	<-entered
	if status, read := send(t, a, "/parcels", parcelBody); status != http.StatusServiceUnavailable || read != 0 {
		t.Errorf("the overflow: %d, %d bytes read; want 503 and none", status, read)
	}
	close(leave)
	if status := <-first; status != http.StatusNoContent {
		t.Errorf("the request that held the place: %d", status)
	}
}

// The answer of a refused request does not wait for its body: the caller of
// this one never sends it. The connection closes after the answer.
func TestARefusalDoesNotWaitForTheBody(t *testing.T) {
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels", take, app.CheckHeaders(func(context.Context, http.Header) error { return app.Forbidden("no") }))
	a, err := startPolicies(t, []*app.Service{s})
	if err != nil {
		t.Fatal(err)
	}
	resp := answerOn(t, dial(t, a, "/parcels", parcelBody, ""))
	if resp.StatusCode != http.StatusForbidden || !resp.Close {
		t.Errorf("answered %d, close %v; want 403 on a connection that closes", resp.StatusCode, resp.Close)
	}
}

// A caller still sending its body reads the whole answer that refuses it, with
// when to come back, although the connection closes: it reads while it sends,
// as an HTTP client does.
func TestACallerStillSendingReadsTheRefusal(t *testing.T) {
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels", take, app.RateLimit(tooSlow, 1))
	a, err := startPolicies(t, []*app.Service{s})
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := send(t, a, "/parcels", parcelBody); status != http.StatusNoContent {
		t.Fatalf("the request that takes the token: %d", status)
	}
	body := strings.Repeat("x", 32<<20)
	c := dial(t, a, "/parcels", body, body[:1024])
	sent := make(chan int64, 1)
	go func() {
		// The connection closes under the sender: how far it got is what says
		// it was still sending.
		n, sendErr := io.Copy(c, strings.NewReader(body[1024:]))
		if sendErr == nil {
			n = int64(len(body))
		}
		sent <- n
	}()
	resp := answerOn(t, c)
	answer, readErr := io.ReadAll(resp.Body)
	if readErr != nil || resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(answer), app.WireRateLimited) {
		t.Errorf("answered %d %q, %v; want the whole 429", resp.StatusCode, answer, readErr)
	}
	if after, _ := strconv.Atoi(resp.Header.Get("Retry-After")); after < 1 || !resp.Close {
		t.Errorf("Retry-After %q, close %v", resp.Header.Get("Retry-After"), resp.Close)
	}
	if n := <-sent; n == int64(len(body)) {
		t.Error("the whole body was sent: the caller was not refused while it sent")
	}
}

// An exposed command has two buckets, its exposure's and its own: a request
// takes one token of each, and a dispatch in process one of the command's
// alone. The command's limit judges an input that was read.
func TestARequestTakesOneTokenOfEachBucket(t *testing.T) {
	s := app.NewService("post", "Parcels.")
	c := s.Command("take", take, app.RateLimit(tooSlow, 3)).
		Expose("POST /parcels", app.Anyone(), app.RateLimit(tooSlow, 3))
	a, err := startPolicies(t, []*app.Service{s})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if status, read := send(t, a, "/parcels", parcelBody); status != http.StatusNoContent || read != len(parcelBody) {
			t.Fatalf("request %d: %d, %d bytes read", i, status, read)
		}
	}
	if _, err := c.Dispatch(t.Context(), parcel{Note: "in process"}); err != nil {
		t.Fatalf("the command's third token: %v", err)
	}
	if _, err := c.Dispatch(t.Context(), parcel{Note: "in process"}); err == nil {
		t.Error("a fourth run of the command was admitted")
	}
	if status, read := send(t, a, "/parcels", parcelBody); status != http.StatusTooManyRequests || read != len(parcelBody) {
		t.Errorf("the command's refusal: %d, %d bytes read; want 429 on a body read", status, read)
	}
	if status, read := send(t, a, "/parcels", parcelBody); status != http.StatusTooManyRequests || read != 0 {
		t.Errorf("the exposure's refusal: %d, %d bytes read; want 429 and none", status, read)
	}
}

// A request takes its token before its body is judged: one whose body is
// refused has taken it.
func TestARefusedBodyHasTakenItsToken(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"not JSON", `{"note":`},
		{"against its validate tags", `{"note":""}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := app.NewService("post", "Parcels.")
			s.Endpoint("POST /parcels", take, app.RateLimit(tooSlow, 1))
			a, err := startPolicies(t, []*app.Service{s})
			if err != nil {
				t.Fatal(err)
			}
			if status, _ := send(t, a, "/parcels", tc.body); status != http.StatusBadRequest {
				t.Fatalf("the body: %d, want 400", status)
			}
			if status, _ := send(t, a, "/parcels", parcelBody); status != http.StatusTooManyRequests {
				t.Errorf("the next request: %d, want 429", status)
			}
		})
	}
}

// A caller that sends its body too slowly gives its place in the bulkhead
// back once the body is out of time, and is answered 408.
func TestASlowBodyGivesItsPlaceBack(t *testing.T) {
	clk := clock.NewManualClock(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
	admitted := make(chan struct{}, 2)
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels", take, app.Bulkhead(1), app.CheckHeaders(func(context.Context, http.Header) error {
		admitted <- struct{}{}
		return nil
	}))
	a, err := startPolicies(t, []*app.Service{s}, app.Clock(clk))
	if err != nil {
		t.Fatal(err)
	}
	c := dial(t, a, "/parcels", parcelBody, parcelBody[:4])
	<-admitted
	if status, read := send(t, a, "/parcels", parcelBody); status != http.StatusServiceUnavailable || read != 0 {
		t.Fatalf("while the place is held: %d, %d bytes read", status, read)
	}
	answered := make(chan struct{})
	ticking := make(chan struct{})
	go func() {
		defer close(ticking)
		// The body's timer starts after the headers' check: the clock is
		// advanced until the answer comes.
		for {
			select {
			case <-answered:
				return
			case <-time.After(5 * time.Millisecond):
				clk.Advance(app.DefaultBodyTimeout)
			}
		}
	}()
	resp, readErr := http.ReadResponse(bufio.NewReader(c), nil)
	close(answered)
	<-ticking
	if readErr != nil {
		t.Fatalf("no answer to the slow body: %v", readErr)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestTimeout || !resp.Close {
		t.Errorf("the slow body: %d, close %v; want 408 on a connection that closes", resp.StatusCode, resp.Close)
	}
	if status, _ := send(t, a, "/parcels", parcelBody); status != http.StatusNoContent {
		t.Errorf("the next request: %d, want the place given back", status)
	}
}

// A handler's deadline starts once the request is read: the time its body
// took is not the handler's.
func TestATimeoutLeavesOutTheBody(t *testing.T) {
	clk := clock.NewManualClock(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
	admitted := make(chan struct{}, 1)
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels", take, app.Timeout(time.Second), app.CheckHeaders(func(context.Context, http.Header) error {
		admitted <- struct{}{}
		return nil
	}))
	a, err := startPolicies(t, []*app.Service{s}, app.Clock(clk))
	if err != nil {
		t.Fatal(err)
	}
	c := dial(t, a, "/parcels", parcelBody, parcelBody[:4])
	<-admitted
	clk.Advance(time.Minute)
	if _, err := io.WriteString(c, parcelBody[4:]); err != nil {
		t.Fatal(err)
	}
	if resp := answerOn(t, c); resp.StatusCode != http.StatusNoContent || resp.Close {
		t.Errorf("answered %d, close %v; want 204 on a connection kept", resp.StatusCode, resp.Close)
	}
}

// A check of the headers reads a copy of them, in the order given; its error
// is answered as a handler's, a panic as an internal error. A call in process
// has no headers, and none is checked.
func TestTheHeadersAreCheckedBeforeTheBody(t *testing.T) {
	var asked []string
	s := app.NewService("post", "Parcels.")
	e := s.Endpoint("POST /parcels", take, app.Name("take"),
		app.CheckHeaders(func(_ context.Context, h http.Header) error {
			asked = append(asked, "first")
			switch h.Get("X-Seal") {
			case "":
				return app.Unauthenticated("no seal")
			case "broken":
				return errors.New("a private detail")
			case "panic":
				panic("a private detail")
			}
			h.Set("X-Seal", "changed")
			return nil
		}),
		app.CheckHeaders(func(_ context.Context, h http.Header) error {
			asked = append(asked, "second:"+h.Get("X-Seal"))
			return nil
		}))
	a, err := startPolicies(t, []*app.Service{s})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		seal   string
		status int
		read   int
	}{
		{"", http.StatusUnauthorized, 0},
		{"broken", http.StatusInternalServerError, 0},
		{"panic", http.StatusInternalServerError, 0},
		{"whole", http.StatusNoContent, len(parcelBody)},
	} {
		if status, read := send(t, a, "/parcels", parcelBody, "X-Seal", tc.seal); status != tc.status || read != tc.read {
			t.Errorf("seal %q: %d, %d bytes read; want %d and %d", tc.seal, status, read, tc.status, tc.read)
		}
	}
	if want := []string{"first", "first", "first", "first", "second:whole"}; !slices.Equal(asked, want) {
		t.Errorf("the checks ran as %v, want %v", asked, want)
	}
	if _, err := e.Call(t.Context(), parcel{Note: "in process"}); err != nil || len(asked) != 5 {
		t.Errorf("in process: %v, %d checks", err, len(asked))
	}
}

// A nil check stops the start, on an endpoint and on an exposure.
func TestANilHeadersCheckIsRefused(t *testing.T) {
	endpoint := app.NewService("post", "Parcels.")
	endpoint.Endpoint("POST /parcels", take, app.CheckHeaders(nil))
	exposure := app.NewService("post", "Parcels.")
	exposure.Command("take", take).Expose("POST /parcels", app.Anyone(), app.CheckHeaders(nil))
	for name, s := range map[string]*app.Service{"an endpoint": endpoint, "an exposure": exposure} {
		if _, err := startPolicies(t, []*app.Service{s}); err == nil || !strings.Contains(err.Error(), "nil headers check") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The graph draws a route's pipeline in the order a request runs it.
func TestTheGraphDrawsWhatRefusesBeforeTheBody(t *testing.T) {
	s := app.NewService("post", "Parcels.")
	pass := func(context.Context, http.Header) error { return nil }
	s.Endpoint("POST /parcels", take, app.Name("take"), app.Timeout(time.Second), app.RateLimit(1, 1),
		app.Bulkhead(2), app.CheckHeaders(pass), app.BodyTimeout(5*time.Second))
	a, err := startPolicies(t, []*app.Service{s})
	if err != nil {
		t.Fatal(err)
	}
	pipeline := a.Graph().Node("post/endpoint/take").Endpoint.Pipeline
	expectPipeline(t, "take", pipeline, "ratelimit", "bulkhead", "headers", "decode", "validate", "timeout")
	for _, m := range pipeline {
		if m.Kind == "decode" && m.Config["timeout"] != "5s" {
			t.Errorf("the body's bound is drawn as %q", m.Config["timeout"])
		}
	}
}
