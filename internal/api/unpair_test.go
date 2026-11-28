package api

import (
	"net/http"
	"testing"
)

func TestUnpairSelf(t *testing.T) {
	e := newEnv(t)
	tok := e.pair(t)
	if code, _ := e.do(t, "DELETE", "/v1/pair", "", ""); code != http.StatusUnauthorized {
		t.Errorf("unpair without token: %d", code)
	}
	if code, _ := e.do(t, "DELETE", "/v1/pair", "wrong", ""); code != http.StatusUnauthorized {
		t.Errorf("unpair with a wrong token: %d", code)
	}
	// A second device stays paired.
	code, body := e.do(t, "POST", "/v1/pair", "", `{"name":"iPad","pin":"5678"}`)
	if code != http.StatusAccepted {
		t.Fatal(body)
	}
	id := body["pair_id"].(string)
	e.do(t, "POST", "/v1/admin/pairings/approve", "", `{"pin":"5678"}`, "X-Sunlight-Admin", e.admin)
	_, body = e.do(t, "GET", "/v1/pair/"+id, "", "")
	other := body["token"].(string)

	if code, _ := e.do(t, "DELETE", "/v1/pair", tok, ""); code != http.StatusNoContent {
		t.Fatalf("unpair: %d", code)
	}
	if code, _ := e.do(t, "GET", "/v1/games", tok, ""); code != http.StatusUnauthorized {
		t.Errorf("token still valid after unpair: %d", code)
	}
	if code, body := e.do(t, "GET", "/v1/info", tok, ""); code != 200 || body["paired"] != false {
		t.Errorf("info after unpair: %v", body)
	}
	if code, _ := e.do(t, "GET", "/v1/games", other, ""); code != 200 {
		t.Errorf("other device lost its token: %d", code)
	}
	_, body = e.do(t, "GET", "/v1/admin/clients", "", "", "X-Sunlight-Admin", e.admin)
	if cs := body["clients"].([]any); len(cs) != 1 || cs[0].(map[string]any)["name"] != "iPad" {
		t.Errorf("clients after unpair: %v", cs)
	}
}
