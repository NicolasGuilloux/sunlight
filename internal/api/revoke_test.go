package api

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"
)

// openStream opens /v1/events with tok and returns the body once the first
// event (snapshot) has arrived.
func openStream(t *testing.T, e *testEnv, tok string) io.ReadCloser {
	t.Helper()
	req, _ := http.NewRequest("GET", e.srv.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("events: %v %v", resp, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	buf := make([]byte, 64)
	if _, err := resp.Body.Read(buf); err != nil {
		t.Fatal(err)
	}
	return resp.Body
}

// watch reads body until the server closes it; the channel gets nil on a
// clean end of stream.
func watch(body io.Reader) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, body)
		done <- err
	}()
	return done
}

// ends reports whether the stream ended cleanly within d.
func ends(done <-chan error, d time.Duration) bool {
	select {
	case err := <-done:
		return err == nil
	case <-time.After(d):
		return false
	}
}

func TestRevokeClosesEventStreams(t *testing.T) {
	e := newEnv(t)
	tok := e.pair(t)
	// A second device, whose stream must stay open.
	code, body := e.do(t, "POST", "/v1/pair", "", `{"name":"iPad","pin":"5678"}`)
	if code != http.StatusAccepted {
		t.Fatal(body)
	}
	id := body["pair_id"].(string)
	e.do(t, "POST", "/v1/admin/pairings/approve", "", `{"pin":"5678"}`, "X-Sunlight-Admin", e.admin)
	_, body = e.do(t, "GET", "/v1/pair/"+id, "", "")
	other := body["token"].(string)

	mine := watch(openStream(t, e, tok))
	theirs := watch(openStream(t, e, other))
	if code, _ := e.do(t, "DELETE", "/v1/pair", tok, ""); code != http.StatusNoContent {
		t.Fatalf("unpair: %d", code)
	}
	if !ends(mine, 2*time.Second) {
		t.Error("stream of the revoked token still open")
	}
	if ends(theirs, 200*time.Millisecond) {
		t.Error("stream of another device closed")
	}
	if code, _ := e.do(t, "GET", "/v1/events", tok, ""); code != http.StatusUnauthorized {
		t.Errorf("reconnect after revoke: %d", code)
	}

	// Revoked by the owner (admin API, like `sunlight clients revoke`).
	_, body = e.do(t, "GET", "/v1/admin/clients", "", "", "X-Sunlight-Admin", e.admin)
	cid := body["clients"].([]any)[0].(map[string]any)["id"].(string)
	if code, _ := e.do(t, "DELETE", "/v1/admin/clients/"+cid, "", "", "X-Sunlight-Admin", e.admin); code != http.StatusNoContent {
		t.Fatalf("admin revoke: %d", code)
	}
	if !ends(theirs, 2*time.Second) {
		t.Error("stream still open after the owner revoked the device")
	}
}

func TestPairStatusErrorCodes(t *testing.T) {
	e := newEnv(t)
	_, body := e.do(t, "POST", "/v1/pair", "", `{"name":"iPhone","pin":"1357"}`)
	denied := body["pair_id"].(string)
	if code, _ := e.do(t, "POST", "/v1/admin/pairings/"+denied+"/deny", "", "", "X-Sunlight-Admin", e.admin); code != http.StatusNoContent {
		t.Fatalf("deny: %d", code)
	}
	if code, body := e.do(t, "GET", "/v1/pair/"+denied, "", ""); code != 404 || errCode(body) != "pair_denied" {
		t.Errorf("denied: %d %v", code, body)
	}
	if code, body := e.do(t, "GET", "/v1/pair/0123456789abcdef", "", ""); code != 404 || errCode(body) != "pair_not_found" {
		t.Errorf("unknown: %d %v", code, body)
	}
	e.auth.PairTTL = time.Millisecond
	_, body = e.do(t, "POST", "/v1/pair", "", `{"name":"iPhone","pin":"3579"}`)
	short := body["pair_id"].(string)
	time.Sleep(10 * time.Millisecond)
	if code, body := e.do(t, "GET", "/v1/pair/"+short, "", ""); code != 404 || errCode(body) != "pair_expired" {
		t.Errorf("expired: %d %v", code, body)
	}
	if _, body := e.do(t, "GET", "/v1/info", "", ""); !contains(body["features"].([]any), "pair_denied") {
		t.Errorf("features %v", body["features"])
	}
}

func contains(list []any, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func TestPairCancel(t *testing.T) {
	e := newEnv(t)
	_, body := e.do(t, "POST", "/v1/pair", "", `{"name":"Mac","pin":"8642"}`)
	id := body["pair_id"].(string)
	if code, _ := e.do(t, "DELETE", "/v1/pair/"+id, "", ""); code != http.StatusNoContent {
		t.Fatalf("cancel: %d", code)
	}
	if _, body := e.do(t, "GET", "/v1/admin/pairings", "", "", "X-Sunlight-Admin", e.admin); len(body["pairings"].([]any)) != 0 {
		t.Errorf("still pending: %v", body)
	}
	for _, path := range []string{"/v1/pair/" + id, "/v1/pair/unknown"} {
		if code, body := e.do(t, "DELETE", path, "", ""); code != 404 || errCode(body) != "pair_not_found" {
			t.Errorf("DELETE %s: %d %v", path, code, body)
		}
	}
	if code, body := e.do(t, "GET", "/v1/pair/"+id, "", ""); code != 404 || errCode(body) != "pair_not_found" {
		t.Errorf("GET after cancel: %d %v", code, body)
	}
	if _, body := e.do(t, "GET", "/v1/info", "", ""); !contains(body["features"].([]any), "pair_cancel") {
		t.Errorf("features %v", body["features"])
	}
}
