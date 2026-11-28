package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mcpEcho(t *testing.T, wantAuth string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != wantAuth && r.Header.Get("X-Sunlight-Admin") != wantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":{"message":"bad token"}}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(`"id"`)) {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"path":"` + r.URL.Path + `"}}` + "\n"))
	})
}

func TestMCPBridgeRemote(t *testing.T) {
	srv := httptest.NewTLSServer(mcpEcho(t, "Bearer slmcp_x"))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	fp := hex.EncodeToString(sum[:])
	in := `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n" + `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"

	b := mcpBridge{url: srv.URL, token: "slmcp_x", fingerprint: fp}
	b.http = pinnedHTTPClient(fp)
	var out bytes.Buffer
	if err := b.serve(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != `{"jsonrpc":"2.0","id":1,"result":{"path":"/mcp"}}`+"\n" {
		t.Errorf("output %q", got)
	}

	// Wrong certificate: the request id gets an error, the client does not hang.
	b.http = pinnedHTTPClient(strings.Repeat("0", 64))
	out.Reset()
	b.serve(strings.NewReader(in), &out)
	if !strings.Contains(out.String(), `"id":1`) || !strings.Contains(out.String(), "fingerprint mismatch") {
		t.Errorf("mismatch output %q", out.String())
	}
}

func TestMCPBridgeLocal(t *testing.T) {
	srv := httptest.NewServer(mcpEcho(t, "admin-token"))
	defer srv.Close()
	dir := t.TempDir()
	if err := writeAdminFile(filepath.Join(dir, "admin.json"), srv.URL, "admin-token"); err != nil {
		t.Fatal(err)
	}
	b := mcpBridge{dataDir: dir, http: http.DefaultClient}
	var out bytes.Buffer
	b.serve(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), &out)
	if !strings.Contains(out.String(), "/v1/admin/mcp") {
		t.Errorf("output %q", out.String())
	}
	os.Remove(filepath.Join(dir, "admin.json"))
	out.Reset()
	b.serve(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), &out)
	if !strings.Contains(out.String(), "does not seem to run") {
		t.Errorf("no server: %q", out.String())
	}
}
