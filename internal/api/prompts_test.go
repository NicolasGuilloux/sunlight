package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/prompt"
	"github.com/NicolasGuilloux/sunlight/internal/tlscert"
)

func withPrompts(s *Server) {
	s.Prompts = prompt.NewManager(s.Events, "en", discardLogger())
}

func libraryPrompt() prompt.Prompt {
	return prompt.Prompt{Provider: "steam", GameID: "620", GameName: "Portal 2", Title: "Where to install Portal 2?",
		Options: []prompt.Option{
			{ID: "/games", Label: "/games", Detail: "412 GB free", Recommended: true},
			{ID: "/small", Label: "/small", Detail: "2 GB free", Disabled: true, DisabledReason: "Not enough space"},
			{ID: "/other", Label: "/other", Detail: "100 GB free"},
		}}
}

func TestPromptsAPI(t *testing.T) {
	e := newEnvWith(t, withPrompts)
	tok := e.pair(t)

	_, info := e.do(t, "GET", "/v1/info", "", "")
	if !slices.Contains(features(info), "prompts") {
		t.Errorf("features %v", info["features"])
	}
	if code, body := e.do(t, "GET", "/v1/prompts", tok, ""); code != 200 || len(body["prompts"].([]any)) != 0 {
		t.Fatalf("empty list: %d %v", code, body)
	}

	tk, err := e.server.Prompts.Open(libraryPrompt())
	if err != nil {
		t.Fatal(err)
	}
	id := tk.ID()
	code, body := e.do(t, "GET", "/v1/prompts", tok, "")
	list := body["prompts"].([]any)
	if code != 200 || len(list) != 1 {
		t.Fatalf("list: %d %v", code, body)
	}
	p := list[0].(map[string]any)
	if p["id"] != id || p["provider"] != "steam" || p["game_id"] != "620" || p["game_name"] != "Portal 2" ||
		p["kind"] != "choice" || p["state"] != "open" || p["created_at"] == nil || p["expires_at"] == nil || p["answer"] != nil {
		t.Errorf("prompt %v", p)
	}
	opts := p["options"].([]any)
	small := opts[1].(map[string]any)
	if len(opts) != 3 || opts[0].(map[string]any)["recommended"] != true || small["disabled"] != true || small["disabled_reason"] != "Not enough space" || opts[2].(map[string]any)["recommended"] != nil {
		t.Errorf("options %v", opts)
	}
	if code, body := e.do(t, "GET", "/v1/prompts/"+id, tok, ""); code != 200 || body["id"] != id {
		t.Errorf("get: %d %v", code, body)
	}

	// Errors.
	for _, c := range []struct {
		method, path, body string
		code               int
		err                string
	}{
		{"GET", "/v1/prompts/nope", "", 404, "prompt_not_found"},
		{"POST", "/v1/prompts/nope/answer", `{"option":"/games"}`, 404, "prompt_not_found"},
		{"POST", "/v1/prompts/nope/cancel", "", 404, "prompt_not_found"},
		{"POST", "/v1/prompts/" + id + "/answer", `{"option":"/small"}`, 400, "invalid_option"},
		{"POST", "/v1/prompts/" + id + "/answer", `{"option":"/nope"}`, 400, "invalid_option"},
		{"POST", "/v1/prompts/" + id + "/answer", `{}`, 400, "invalid_option"},
		{"POST", "/v1/prompts/" + id + "/answer", `{`, 400, "bad_request"},
	} {
		if code, body := e.do(t, c.method, c.path, tok, c.body); code != c.code || errCode(body) != c.err {
			t.Errorf("%s %s %s: %d %v, want %d %s", c.method, c.path, c.body, code, body, c.code, c.err)
		}
	}

	// The answer reaches the provider waiting on the ticket.
	got := make(chan string, 1)
	go func() {
		ans, _ := tk.Wait(context.Background())
		got <- ans
	}()
	code, body = e.do(t, "POST", "/v1/prompts/"+id+"/answer", tok, `{"option":"/other"}`)
	if code != 200 || body["state"] != "answered" || body["answer"] != "/other" {
		t.Fatalf("answer: %d %v", code, body)
	}
	if ans := <-got; ans != "/other" {
		t.Errorf("provider got %q", ans)
	}
	// Closed: listed no more, still readable, later answers and cancels get 409.
	if _, body := e.do(t, "GET", "/v1/prompts", tok, ""); len(body["prompts"].([]any)) != 0 {
		t.Errorf("answered prompt still listed")
	}
	if code, body := e.do(t, "GET", "/v1/prompts/"+id, tok, ""); code != 200 || body["state"] != "answered" {
		t.Errorf("get answered: %d %v", code, body)
	}
	if code, body := e.do(t, "POST", "/v1/prompts/"+id+"/answer", tok, `{"option":"/games"}`); code != 409 || errCode(body) != "prompt_closed" {
		t.Errorf("second answer: %d %v", code, body)
	}
	if code, body := e.do(t, "POST", "/v1/prompts/"+id+"/cancel", tok, ""); code != 409 || errCode(body) != "prompt_closed" {
		t.Errorf("cancel answered: %d %v", code, body)
	}
}

func TestPromptFirstAnswerWinsOverHTTP(t *testing.T) {
	e := newEnvWith(t, withPrompts)
	tok := e.pair(t)
	tk, _ := e.server.Prompts.Open(libraryPrompt())
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			opt := []string{"/games", "/other"}[i%2]
			code, _ := e.do(t, "POST", "/v1/prompts/"+tk.ID()+"/answer", tok, `{"option":"`+opt+`"}`)
			mu.Lock()
			codes[code]++
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if codes[200] != 1 || codes[409] != 7 {
		t.Errorf("codes %v", codes)
	}
}

func TestPromptCancelAndExpiryAbort(t *testing.T) {
	e := newEnvWith(t, withPrompts)
	tok := e.pair(t)
	tk, _ := e.server.Prompts.Open(libraryPrompt())
	res := make(chan error, 1)
	go func() {
		_, err := tk.Wait(context.Background())
		res <- err
	}()
	code, body := e.do(t, "POST", "/v1/prompts/"+tk.ID()+"/cancel", tok, "")
	if code != 200 || body["state"] != "cancelled" || body["answer"] != nil {
		t.Fatalf("cancel: %d %v", code, body)
	}
	if err := <-res; err != prompt.ErrCancelled {
		t.Errorf("operation got %v", err)
	}

	e.server.Prompts.TTL = 30 * time.Millisecond
	tk, _ = e.server.Prompts.Open(libraryPrompt())
	if _, err := tk.Wait(context.Background()); err != prompt.ErrExpired {
		t.Errorf("expiry: %v", err)
	}
	if code, body := e.do(t, "GET", "/v1/prompts/"+tk.ID(), tok, ""); code != 200 || body["state"] != "expired" {
		t.Errorf("expired prompt: %d %v", code, body)
	}
	if code, body := e.do(t, "POST", "/v1/prompts/"+tk.ID()+"/answer", tok, `{"option":"/games"}`); code != 409 || errCode(body) != "prompt_closed" {
		t.Errorf("answer expired: %d %v", code, body)
	}
}

// sseReader reads events from /v1/events.
type sseReader struct {
	lines chan string
}

func openSSE(t *testing.T, e *testEnv, tok string) *sseReader {
	t.Helper()
	req, _ := http.NewRequest("GET", e.srv.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	r := &sseReader{lines: make(chan string, 64)}
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			r.lines <- sc.Text()
		}
		close(r.lines)
	}()
	return r
}

// next returns the next event of type typ (others are skipped).
func (r *sseReader) next(t *testing.T, typ string) map[string]any {
	t.Helper()
	deadline := time.After(3 * time.Second)
	var event string
	for {
		select {
		case <-deadline:
			t.Fatalf("no %s event", typ)
		case l, ok := <-r.lines:
			if !ok {
				t.Fatalf("stream closed before %s", typ)
			}
			switch {
			case strings.HasPrefix(l, "event: "):
				event = strings.TrimPrefix(l, "event: ")
			case strings.HasPrefix(l, "data: ") && event == typ:
				var ev map[string]any
				json.Unmarshal([]byte(strings.TrimPrefix(l, "data: ")), &ev)
				return ev
			}
		}
	}
}

func TestPromptEvents(t *testing.T) {
	e := newEnvWith(t, withPrompts)
	tok := e.pair(t)
	sse := openSSE(t, e, tok)
	snap := sse.next(t, "snapshot")
	if ps, ok := snap["data"].(map[string]any)["prompts"].([]any); !ok || len(ps) != 0 {
		t.Errorf("snapshot %v", snap)
	}
	tk, _ := e.server.Prompts.Open(libraryPrompt())
	created := sse.next(t, "prompt.created")
	p, _ := created["data"].(map[string]any)["prompt"].(map[string]any)
	if p["id"] != tk.ID() || p["state"] != "open" || len(p["options"].([]any)) != 3 {
		t.Errorf("prompt.created %v", created)
	}
	e.do(t, "POST", "/v1/prompts/"+tk.ID()+"/answer", tok, `{"option":"/games"}`)
	closed := sse.next(t, "prompt.closed")
	d := closed["data"].(map[string]any)
	if d["id"] != tk.ID() || d["state"] != "answered" || d["answer"] != "/games" || len(d) != 3 {
		t.Errorf("prompt.closed %v", closed)
	}
	tk, _ = e.server.Prompts.Open(libraryPrompt())
	sse.next(t, "prompt.created")
	e.do(t, "POST", "/v1/prompts/"+tk.ID()+"/cancel", tok, "")
	d = sse.next(t, "prompt.closed")["data"].(map[string]any)
	if d["state"] != "cancelled" || d["answer"] != nil {
		t.Errorf("cancel event %v", d)
	}
}

func TestPromptAuth(t *testing.T) {
	f := newSunshineFixture(t)
	e := newTLSEnv(t, f, tlscert.SunshineAuto, f.key)
	withPrompts(e.server)

	tk, _ := e.server.Prompts.Open(libraryPrompt())
	answer := func(c *http.Client, hdr map[string]string, option string) int {
		req, _ := http.NewRequest("POST", e.url+"/v1/prompts/"+tk.ID()+"/answer", strings.NewReader(`{"option":"`+option+`"}`))
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}

	// No authentication: refused, for reading and answering.
	anon := tlsClient(nil, nil)
	if code, _ := e.call(t, anon, "GET", "/v1/prompts", ""); code != 401 {
		t.Errorf("anonymous list: %d", code)
	}
	if code := answer(anon, nil, "/games"); code != 401 {
		t.Errorf("anonymous answer: %d", code)
	}
	// Sunshine-paired device (client certificate, no token).
	paired := tlsClient(&f.client, nil)
	if code, body := e.call(t, paired, "GET", "/v1/prompts", ""); code != 200 || len(body["prompts"].([]any)) != 1 {
		t.Errorf("sunshine device list: %d %v", code, body)
	}
	if code, body := e.call(t, paired, "GET", "/v1/prompts/"+tk.ID(), ""); code != 200 || body["id"] != tk.ID() {
		t.Errorf("sunshine device get: %d %v", code, body)
	}
	// Device token.
	tok := e.pair(t)
	if code, body := e.call(t, anon, "GET", "/v1/prompts", tok); code != 200 || len(body["prompts"].([]any)) != 1 {
		t.Errorf("token list: %d %v", code, body)
	}
	// A Sunshine device answers; the token then gets prompt_closed.
	if code := answer(paired, nil, "/other"); code != 200 {
		t.Errorf("sunshine device answer: %d", code)
	}
	if code := answer(anon, map[string]string{"Authorization": "Bearer " + tok}, "/games"); code != 409 {
		t.Errorf("token answer after the device: %d", code)
	}
	tk, _ = e.server.Prompts.Open(libraryPrompt())
	if code := answer(anon, map[string]string{"Authorization": "Bearer " + tok}, "/other"); code != 200 {
		t.Errorf("token answer: %d", code)
	}
}

func TestPromptWebSession(t *testing.T) {
	e, _ := newWebEnv(t)
	withPrompts(e.server)
	cookie, csrf := webLogin(t, e)
	ck := "sunlight_session=" + cookie
	tk, _ := e.server.Prompts.Open(libraryPrompt())
	if code, body := e.do(t, "GET", "/v1/prompts", "", "", "Cookie", ck); code != 200 || len(body["prompts"].([]any)) != 1 {
		t.Errorf("web list: %d %v", code, body)
	}
	if code, _ := e.do(t, "POST", "/v1/prompts/"+tk.ID()+"/answer", "", `{"option":"/games"}`, "Cookie", ck); code != 401 {
		t.Errorf("web answer without CSRF: %d", code)
	}
	if code, body := e.do(t, "POST", "/v1/prompts/"+tk.ID()+"/answer", "", `{"option":"/games"}`, "Cookie", ck, "X-Sunlight-CSRF", csrf); code != 200 || body["answer"] != "/games" {
		t.Errorf("web answer: %d %v", code, body)
	}
	tk, _ = e.server.Prompts.Open(libraryPrompt())
	if code, body := e.do(t, "POST", "/v1/prompts/"+tk.ID()+"/cancel", "", "", "Cookie", ck, "X-Sunlight-CSRF", csrf); code != 200 || body["state"] != "cancelled" {
		t.Errorf("web cancel: %d %v", code, body)
	}
}

func TestPromptsDisabled(t *testing.T) {
	e := newEnv(t)
	tok := e.pair(t)
	if code, body := e.do(t, "GET", "/v1/prompts", tok, ""); code != 501 || errCode(body) != "not_supported" {
		t.Errorf("without prompts: %d %v", code, body)
	}
}
