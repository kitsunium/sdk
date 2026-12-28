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
	return dialAt(t, strings.TrimPrefix(a.URL(), "http://"), a, path, body, sent)
}

// dialAt is dial on the server at address, which serves a.
func dialAt(t *testing.T, address string, a *app.App, path, body, sent string) net.Conn {
	t.Helper()
	return dialText(t, address, head(a, path, body)+sent)
}

// dialText opens a connection to address and writes text on it.
func dialText(t *testing.T, address, text string) net.Conn {
	t.Helper()
	c, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	writeOn(t, c, text)
	return c
}

// head is the head of a request to a that announces body.
func head(a *app.App, path, body string, headers ...string) string {
	h := "POST " + path + " HTTP/1.1\r\nHost: " + strings.TrimPrefix(a.URL(), "http://") +
		"\r\nContent-Type: application/json\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n"
	for i := 0; i+1 < len(headers); i += 2 {
		h += headers[i] + ": " + headers[i+1] + "\r\n"
	}
	return h + "\r\n"
}

// writeOn sends text on c.
func writeOn(t *testing.T, c net.Conn, text string) {
	t.Helper()
	if _, err := io.WriteString(c, text); err != nil {
		t.Fatal(err)
	}
}

// served serves a by a server whose write bound is within, and returns its
// address: the framework's own bounds are too long for a test.
func served(t *testing.T, a *app.App, within time.Duration) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(a.Handler())
	srv.Config.WriteTimeout = within
	srv.Start()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// answerOn reads the answer that comes on c.
func answerOn(t *testing.T, c net.Conn) *http.Response {
	t.Helper()
	return nextAnswer(t, bufio.NewReader(c))
}

// nextAnswer reads the next answer of a connection.
func nextAnswer(t *testing.T, r *bufio.Reader) *http.Response {
	t.Helper()
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// whole reads the whole body of an answer.
func whole(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("a cut answer: %v", err)
	}
	return string(b)
}

// awaited is what comes on c, which a test never waits for without end.
func awaited[T any](t *testing.T, c <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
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
		{"the authentication", 0, http.StatusUnauthorized, []app.EndpointConfigurer{app.Auth()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := 0
			s := app.NewService("post", "Parcels.")
			s.Endpoint("POST /parcels", func(context.Context, parcel) (app.EmptyValue, error) {
				runs++
				return app.EmptyValue{}, nil
			}, append(tc.opts, app.Name("take"))...)
			a, err := startPolicies(t, []*app.Service{s, Staff})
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
	entered, leave := make(chan struct{}, 2), make(chan struct{})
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
	awaited(t, entered, "the first request")
	if status, read := send(t, a, "/parcels", parcelBody); status != http.StatusServiceUnavailable || read != 0 {
		t.Errorf("the overflow: %d, %d bytes read; want 503 and none", status, read)
	}
	close(leave)
	if status := awaited(t, first, "its answer"); status != http.StatusNoContent {
		t.Errorf("the request that held the place: %d", status)
	}
}

// A check of the headers runs once the caller is known and the limits passed:
// it reads the user, and a request it refuses has taken its token.
func TestTheHeadersAreCheckedAfterTheUserAndTheLimits(t *testing.T) {
	var asked []app.UID
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels", take, app.Auth(), app.RateLimit(tooSlow, 1), app.CheckHeaders(func(ctx context.Context, _ http.Header) error {
		id, _ := app.UserID(ctx)
		asked = append(asked, id)
		return app.Forbidden("no")
	}))
	a, err := startPolicies(t, []*app.Service{s, Staff})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		badge  string
		status int
	}{
		{"nobody", http.StatusUnauthorized},
		{"alice", http.StatusForbidden},
		{"alice", http.StatusTooManyRequests},
	} {
		if status, read := send(t, a, "/parcels", parcelBody, "X-Badge", tc.badge); status != tc.status || read != 0 {
			t.Errorf("%s: %d, %d bytes read; want %d and none", tc.badge, status, read, tc.status)
		}
	}
	if want := []app.UID{"alice"}; !slices.Equal(asked, want) {
		t.Errorf("the check ran for %v, want %v", asked, want)
	}
}

// addressed is a request with a field of its path beside its body.
type addressed struct {
	ID   int    `path:"id"`
	Note string `json:"note"`
}

// A wrong parameter refuses the request before its body, and the body never
// decides a parameter.
func TestAWrongParameterLeavesTheBodyUnread(t *testing.T) {
	var got []addressed
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels/{id}", func(_ context.Context, in addressed) (app.EmptyValue, error) {
		got = append(got, in)
		return app.EmptyValue{}, nil
	}, app.Name("take"))
	a, err := startPolicies(t, []*app.Service{s})
	if err != nil {
		t.Fatal(err)
	}
	if status, read := send(t, a, "/parcels/seven", parcelBody); status != http.StatusBadRequest || read != 0 {
		t.Errorf("a wrong parameter: %d, %d bytes read; want 400 and none", status, read)
	}
	if status, read := send(t, a, "/parcels/7", parcelBody); status != http.StatusNoContent || read != len(parcelBody) {
		t.Errorf("a right one: %d, %d bytes read", status, read)
	}
	if want := []addressed{{ID: 7, Note: "fragile"}}; !slices.Equal(got, want) {
		t.Errorf("the handler got %+v, want %+v", got, want)
	}
}

// The answer of a refused request waits a bounded time for its body: the
// caller of these never sends it. It is answered whole, then its connection
// closes.
func TestARefusalWaitsABoundedTimeForTheBody(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		opt    app.EndpointConfigurer
	}{
		{"the authentication", http.StatusUnauthorized, app.Auth()},
		{"a check of the headers", http.StatusForbidden, app.CheckHeaders(func(context.Context, http.Header) error { return app.Forbidden("no") })},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := app.NewService("post", "Parcels.")
			s.Endpoint("POST /parcels", take, tc.opt)
			a, err := startPolicies(t, []*app.Service{s, Staff})
			if err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			r := bufio.NewReader(dialAt(t, served(t, a, time.Second), a, "/parcels", parcelBody, ""))
			resp := nextAnswer(t, r)
			answer := whole(t, resp)
			if resp.StatusCode != tc.status || !strings.Contains(answer, `"code"`) || !resp.Close {
				t.Errorf("answered %d %q, close %v; want the whole %d on a connection that closes", resp.StatusCode, answer, resp.Close, tc.status)
			}
			if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
				t.Errorf("after the answer: %v, want the connection closed", err)
			}
			t.Logf("answered then closed in %v", time.Since(started).Round(time.Millisecond))
		})
	}
}

// A refusal that comes late still has its time: the answer of a check that took
// most of the server's write bound waits for the body, then is sent whole.
func TestALateRefusalHasItsTime(t *testing.T) {
	const write = time.Second
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels", take, app.CheckHeaders(func(context.Context, http.Header) error {
		time.Sleep(write * 8 / 10)
		return app.Forbidden("no")
	}))
	a, err := startPolicies(t, []*app.Service{s})
	if err != nil {
		t.Fatal(err)
	}
	resp := answerOn(t, dialAt(t, served(t, a, write), a, "/parcels", parcelBody, ""))
	if answer := whole(t, resp); resp.StatusCode != http.StatusForbidden || !strings.Contains(answer, app.WireForbidden) {
		t.Errorf("answered %d %q, want the whole 403", resp.StatusCode, answer)
	}
}

// closing is a request's head that closes its connection: said by HTTP/1.1,
// implied by HTTP/1.0.
var closing = map[string]func(head string) string{
	"Connection: close": func(h string) string { return strings.Replace(h, "\r\n\r\n", "\r\nConnection: close\r\n\r\n", 1) },
	"HTTP/1.0":          func(h string) string { return strings.Replace(h, "HTTP/1.1", "HTTP/1.0", 1) },
}

// A caller whose request closes its connection sends its whole body before it
// reads the answer: the refusal is there, not a connection reset.
func TestACallerThatClosesReadsItsRefusal(t *testing.T) {
	body := `{"note":"` + strings.Repeat("x", 200<<10) + `"}`
	for name, closes := range closing {
		t.Run(name, func(t *testing.T) {
			s := app.NewService("post", "Parcels.")
			s.Endpoint("POST /parcels", take, app.RateLimit(tooSlow, 1))
			a, err := startPolicies(t, []*app.Service{s})
			if err != nil {
				t.Fatal(err)
			}
			if status, _ := send(t, a, "/parcels", parcelBody); status != http.StatusNoContent {
				t.Fatalf("the request that takes the token: %d", status)
			}
			c := dialText(t, strings.TrimPrefix(a.URL(), "http://"), closes(head(a, "/parcels", body)))
			// In pieces: the body is still on its way when the request is refused.
			for piece := range slices.Chunk([]byte(body), 16<<10) {
				writeOn(t, c, string(piece))
				time.Sleep(2 * time.Millisecond)
			}
			time.Sleep(50 * time.Millisecond)
			r := bufio.NewReader(c)
			resp := nextAnswer(t, r)
			if answer := whole(t, resp); resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(answer, app.WireRateLimited) || resp.Header.Get("Retry-After") == "" {
				t.Errorf("answered %d %q, Retry-After %q; want the whole 429", resp.StatusCode, answer, resp.Header.Get("Retry-After"))
			}
			if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
				t.Errorf("after the answer: %v, want the connection closed", err)
			}
		})
	}
}

// rearmed is a body whose every read has a bound of its own, as the
// framework's server gives it.
type rearmed struct {
	io.ReadCloser
	to *http.ResponseController
}

// Read bounds the read, then reads.
func (b rearmed) Read(p []byte) (int, error) {
	if err := b.to.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return 0, err
	}
	return b.ReadCloser.Read(p)
}

// What a refusal reads of a body whose request closes its connection is bounded
// as a whole: a caller that sends a little at a time does not hold its answer.
func TestARefusalReadsForABoundedTime(t *testing.T) {
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels", take, app.CheckHeaders(func(context.Context, http.Header) error { return app.Forbidden("no") }))
	a, err := startPolicies(t, []*app.Service{s})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = rearmed{r.Body, http.NewResponseController(w)}
		a.Handler().ServeHTTP(w, r)
	}))
	// The write bound allows the rest thirty seconds: the server's read bound
	// is what ends it.
	srv.Config.WriteTimeout, srv.Config.ReadTimeout = time.Minute, time.Second
	srv.Start()
	t.Cleanup(srv.Close)
	body := strings.Repeat("x", 64<<10)
	started := time.Now()
	c := dialText(t, srv.Listener.Addr().String(), closing["Connection: close"](head(a, "/parcels", body)))
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			if _, err := io.WriteString(c, "x"); err != nil {
				return
			}
		}
	}()
	resp := answerOn(t, c)
	close(stop)
	awaited(t, stopped, "the sender")
	if took := time.Since(started); resp.StatusCode != http.StatusForbidden || took > 5*time.Second {
		t.Errorf("answered %d after %v, want 403 after a second", resp.StatusCode, took)
	}
}

// A caller that finishes sending the body of a refused request keeps its
// connection, and what bounded that body does not reach the next request: not
// its read, not its context.
func TestARefusalsBoundIsNotTheNextRequests(t *testing.T) {
	const write, bound = 3 * time.Second, 3 * time.Second / 2
	for _, tc := range []struct {
		name string
		// slow is how long the second body takes, busy its handler.
		slow, busy time.Duration
	}{
		{"its read", bound + 300*time.Millisecond, 0},
		{"its context", 0, bound + 300*time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ended := make(chan error, 1)
			s := app.NewService("post", "Parcels.")
			s.Endpoint("POST /parcels", func(ctx context.Context, _ parcel) (app.EmptyValue, error) {
				select {
				case <-ctx.Done():
				case <-time.After(tc.busy):
				}
				ended <- ctx.Err()
				return app.EmptyValue{}, nil
			}, app.Name("take"), app.CheckHeaders(func(_ context.Context, h http.Header) error {
				if h.Get("X-Seal") == "" {
					return app.Forbidden("no")
				}
				return nil
			}))
			a, err := startPolicies(t, []*app.Service{s})
			if err != nil {
				t.Fatal(err)
			}
			c := dialAt(t, served(t, a, write), a, "/parcels", parcelBody, parcelBody[:4])
			r := bufio.NewReader(c)
			for _, part := range []string{parcelBody[4:8], parcelBody[8:]} {
				time.Sleep(100 * time.Millisecond)
				writeOn(t, c, part)
			}
			refused := nextAnswer(t, r)
			if whole(t, refused); refused.StatusCode != http.StatusForbidden || refused.Close {
				t.Fatalf("the refusal: %d, close %v; want 403 on a connection kept", refused.StatusCode, refused.Close)
			}
			writeOn(t, c, head(a, "/parcels", parcelBody, "X-Seal", "whole")+parcelBody[:4])
			time.Sleep(tc.slow)
			writeOn(t, c, parcelBody[4:])
			if resp := nextAnswer(t, r); resp.StatusCode != http.StatusNoContent || resp.Close {
				t.Errorf("the next request: %d, close %v; want 204 on a connection kept", resp.StatusCode, resp.Close)
			}
			if err := awaited(t, ended, "the handler"); err != nil {
				t.Errorf("the next request's context: %v", err)
			}
		})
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
	answered, sent := make(chan struct{}), make(chan int, 1)
	go func() {
		// A piece at a time: some systems take a whole body in one write,
		// whatever the other side reads. The connection closes under it.
		n := 1024
		for n < len(body) {
			select {
			case <-answered:
				sent <- n
				return
			case <-time.After(time.Millisecond):
			}
			wrote, sendErr := io.WriteString(c, body[n:min(n+16<<10, len(body))])
			if n += wrote; sendErr != nil {
				break
			}
		}
		sent <- n
	}()
	resp := answerOn(t, c)
	answer, readErr := io.ReadAll(resp.Body)
	close(answered)
	if readErr != nil || resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(answer), app.WireRateLimited) {
		t.Errorf("answered %d %q, %v; want the whole 429", resp.StatusCode, answer, readErr)
	}
	if after, _ := strconv.Atoi(resp.Header.Get("Retry-After")); after < 1 || !resp.Close {
		t.Errorf("Retry-After %q, close %v", resp.Header.Get("Retry-After"), resp.Close)
	}
	if n := awaited(t, sent, "the sender"); n == len(body) {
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
// back once the body is out of time, one minute unless the endpoint says
// otherwise, and is answered 408.
func TestASlowBodyGivesItsPlaceBack(t *testing.T) {
	clk := clock.NewManualClock(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels", take, app.Name("take"), app.Bulkhead(1))
	a, err := startPolicies(t, []*app.Service{s}, app.Clock(clk))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range a.Graph().Node("post/endpoint/take").Endpoint.Pipeline {
		if m.Kind == "decode" && m.Config["timeout"] != "1m0s" {
			t.Errorf("the body's bound is drawn as %q", m.Config["timeout"])
		}
	}
	base := clk.Pending()
	c := dial(t, a, "/parcels", parcelBody, parcelBody[:4])
	armed(t, clk, base+1)
	clk.Advance(time.Minute - time.Millisecond)
	// A bound that ended would give the place back.
	time.Sleep(50 * time.Millisecond)
	if status, read := send(t, a, "/parcels", parcelBody); status != http.StatusServiceUnavailable || read != 0 {
		t.Fatalf("while the place is held: %d, %d bytes read", status, read)
	}
	clk.Advance(time.Millisecond)
	r := bufio.NewReader(c)
	resp := nextAnswer(t, r)
	if whole(t, resp); resp.StatusCode != http.StatusRequestTimeout || !resp.Close {
		t.Errorf("the slow body: %d, close %v; want 408 on a connection that closes", resp.StatusCode, resp.Close)
	}
	if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("after the 408: %v, want the connection closed", err)
	}
	if status, _ := send(t, a, "/parcels", parcelBody); status != http.StatusNoContent {
		t.Errorf("the next request: %d, want the place given back", status)
	}
}

// sealed is a request whose one field runs unseal while it is decoded.
type sealed struct {
	Note seal `json:"note"`
}

// seal is a field with a decoder of its own.
type seal string

// unseal is what decoding a seal runs, set by the test.
var unseal func()

// UnmarshalJSON runs unseal.
func (*seal) UnmarshalJSON([]byte) error {
	unseal()
	return nil
}

// A body whose last byte came while its bound expired is out of time: the
// bound's interruption cancelled the connection's context, so the handler does
// not run on it, and no other request does.
func TestABodyThatEndsAsItsBoundExpiresIsLate(t *testing.T) {
	clk := clock.NewManualClock(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
	var asked context.Context
	unseal = func() {
		clk.Advance(app.DefaultBodyTimeout)
		select {
		case <-asked.Done():
		case <-time.After(5 * time.Second):
			t.Error("the bound did not reach the connection")
		}
	}
	runs := 0
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /parcels", func(context.Context, sealed) (app.EmptyValue, error) {
		runs++
		return app.EmptyValue{}, nil
	}, app.Name("take"), app.Bulkhead(1), app.CheckHeaders(func(ctx context.Context, _ http.Header) error {
		asked = ctx
		return nil
	}))
	a, err := startPolicies(t, []*app.Service{s}, app.Clock(clk))
	if err != nil {
		t.Fatal(err)
	}
	resp := answerOn(t, dial(t, a, "/parcels", parcelBody, parcelBody))
	if resp.StatusCode != http.StatusRequestTimeout || !resp.Close {
		t.Errorf("answered %d, close %v; want 408 on a connection that closes", resp.StatusCode, resp.Close)
	}
	if runs != 0 {
		t.Errorf("the handler ran %d times", runs)
	}
}

// A decoder that panics ends the body's bound with it: nothing waits on the
// clock, and the connection's next request is served past that bound.
func TestAPanicWhileDecodingEndsTheBodysBound(t *testing.T) {
	clk := clock.NewManualClock(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
	unseal = func() { panic("a private detail") }
	s := app.NewService("post", "Parcels.")
	s.Endpoint("POST /sealed", func(context.Context, sealed) (app.EmptyValue, error) { return app.EmptyValue{}, nil },
		app.Name("open"), app.Bulkhead(1))
	s.Endpoint("POST /parcels", take)
	a, err := startPolicies(t, []*app.Service{s}, app.Clock(clk))
	if err != nil {
		t.Fatal(err)
	}
	base := clk.Pending()
	c := dial(t, a, "/sealed", parcelBody, parcelBody)
	r := bufio.NewReader(c)
	resp := nextAnswer(t, r)
	if answer := whole(t, resp); resp.StatusCode != http.StatusInternalServerError || strings.Contains(answer, "private") {
		t.Fatalf("the panic: %d %q", resp.StatusCode, answer)
	}
	armed(t, clk, base)
	clk.Advance(app.DefaultBodyTimeout)
	writeOn(t, c, head(a, "/parcels", parcelBody)+parcelBody)
	if resp := nextAnswer(t, r); resp.StatusCode != http.StatusNoContent {
		t.Errorf("the connection's next request: %d", resp.StatusCode)
	}
}

// The time a body takes is not the answer's: a body that ends, or is cut,
// past the write bound of the server is answered all the same.
func TestAnAnswerHasItsTimeAfterTheBody(t *testing.T) {
	const write = 300 * time.Millisecond
	for _, tc := range []struct {
		name   string
		bound  time.Duration
		rest   string
		status int
	}{
		{"a body out of time", 3 * write, "", http.StatusRequestTimeout},
		{"a body in time", 20 * time.Second, parcelBody[4:], http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := app.NewService("post", "Parcels.")
			s.Endpoint("POST /parcels", take, app.BodyTimeout(tc.bound))
			a, err := startPolicies(t, []*app.Service{s})
			if err != nil {
				t.Fatal(err)
			}
			c := dialAt(t, served(t, a, write), a, "/parcels", parcelBody, parcelBody[:4])
			time.Sleep(2 * write)
			writeOn(t, c, tc.rest)
			resp := answerOn(t, c)
			if whole(t, resp); resp.StatusCode != tc.status {
				t.Errorf("answered %d, want %d", resp.StatusCode, tc.status)
			}
		})
	}
}

// A handler's deadline starts once the request is read: the time its body
// took is not the handler's. Without a bulkhead, nothing bounds the whole body.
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
	base := clk.Pending()
	c := dial(t, a, "/parcels", parcelBody, parcelBody[:4])
	awaited(t, admitted, "the check of the headers")
	time.Sleep(50 * time.Millisecond)
	if n := clk.Pending(); n != base {
		t.Errorf("%d timers wait while the body arrives, want none", n-base)
	}
	clk.Advance(time.Minute)
	writeOn(t, c, parcelBody[4:])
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

// What judges a request is refused at the start when it cannot: a nil check, a
// bound that is not positive, on an endpoint and on an exposure, and either
// given to an implementation, which has no request.
func TestWhatCannotJudgeARequestIsRefused(t *testing.T) {
	pass := func(context.Context, http.Header) error { return nil }
	endpoint := func(opts ...app.EndpointConfigurer) func(*app.Service) {
		return func(s *app.Service) { s.Endpoint("POST /parcels", take, opts...) }
	}
	implementation := func(opt app.EndpointConfigurer) func(*app.Service) {
		return func(s *app.Service) { s.Implement(Quote, fixedPrice, opt) }
	}
	for _, tc := range []struct {
		name    string
		declare func(*app.Service)
		want    string
	}{
		{"a nil check", endpoint(app.CheckHeaders(nil)), "nil headers check"},
		{"a nil check of an exposure", func(s *app.Service) {
			s.Command("take", take).Expose("POST /parcels", app.Anyone(), app.CheckHeaders(nil))
		}, "nil headers check"},
		{"no bound", endpoint(app.BodyTimeout(0)), "BodyTimeout that is not positive"},
		{"no bound after one", endpoint(app.BodyTimeout(5*time.Second), app.BodyTimeout(0)), "BodyTimeout that is not positive"},
		{"no bound before one", endpoint(app.BodyTimeout(-1), app.BodyTimeout(5*time.Second)), "BodyTimeout that is not positive"},
		{"an implementation's check", implementation(app.CheckHeaders(pass)), "is given app.CheckHeaders"},
		{"an implementation's bound", implementation(app.BodyTimeout(time.Second)), "is given app.BodyTimeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := app.NewService("post", "Parcels.")
			tc.declare(s)
			if _, err := startPolicies(t, []*app.Service{s}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Start = %v, want %q", err, tc.want)
			}
		})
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
