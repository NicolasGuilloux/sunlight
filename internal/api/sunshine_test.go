package api

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/sunshine"
	"github.com/NicolasGuilloux/sunlight/internal/tlscert"
)

// sunshineFixture is a fake Sunshine config directory: its server
// certificate and a paired Moonlight client.
type sunshineFixture struct {
	dir, cert, key, state string
	serverFP              string
	client                tls.Certificate // paired in Sunshine
	clientPEM             string
	stranger              tls.Certificate // not paired
}

func genPair(t *testing.T, name string) (certPEM, keyPEM []byte, cert tls.Certificate) {
	t.Helper()
	certPEM, keyPEM, err := tlscert.Generate(name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cert, err = tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return certPEM, keyPEM, cert
}

func newSunshineFixture(t *testing.T) *sunshineFixture {
	t.Helper()
	f := &sunshineFixture{dir: t.TempDir()}
	os.MkdirAll(filepath.Join(f.dir, "credentials"), 0o700)
	f.cert, f.key = filepath.Join(f.dir, "credentials", "cacert.pem"), filepath.Join(f.dir, "credentials", "cakey.pem")
	f.state = filepath.Join(f.dir, "sunshine_state.json")
	certPEM, keyPEM, _ := genPair(t, "Sunshine Gamestream Host")
	os.WriteFile(f.cert, certPEM, 0o644)
	os.WriteFile(f.key, keyPEM, 0o600)
	b, _ := pem.Decode(certPEM)
	sum := sha256.Sum256(b.Bytes)
	f.serverFP = hex.EncodeToString(sum[:])
	clientPEM, _, client := genPair(t, "moonlight-iphone")
	f.client, f.clientPEM = client, string(clientPEM)
	_, _, f.stranger = genPair(t, "stranger")
	f.writeState(t, true)
	return f
}

// writeState writes sunshine_state.json as Sunshine does (strings only),
// with or without the paired iPhone.
func (f *sunshineFixture) writeState(t *testing.T, withClient bool) {
	t.Helper()
	devs := []map[string]string{}
	if withClient {
		devs = append(devs, map[string]string{"name": "iPhone", "cert": f.clientPEM, "uuid": "7BFBC224", "enabled": "true"})
	}
	b, _ := json.Marshal(map[string]any{"root": map[string]any{"uniqueid": "3CD6617F", "named_devices": devs}})
	tmp := f.state + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, f.state); err != nil {
		t.Fatal(err)
	}
}

// tlsEnv serves the API over TLS like `sunlight serve`.
type tlsEnv struct {
	*testEnv
	url     string
	devices *sunshine.Devices
	src     *tlscert.Source
}

func newTLSEnv(t *testing.T, f *sunshineFixture, mode, keyPath string) *tlsEnv {
	t.Helper()
	ownDir := t.TempDir()
	src, err := tlscert.NewSource(mode, f.cert, keyPath, func() (tls.Certificate, error) { return tlscert.LoadOrCreate(ownDir, "pc") }, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	devices := sunshine.OpenDevices(f.state, discardLogger())
	env := newEnvWith(t, func(s *Server) { s.TLS, s.Sunshine = src, devices })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: env.server.Handler(), TLSConfig: &tls.Config{
		GetCertificate: src.GetCertificate, ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS12}}
	go hs.ServeTLS(ln, "", "")
	t.Cleanup(func() { hs.Close() })
	return &tlsEnv{testEnv: env, url: "https://" + ln.Addr().String(), devices: devices, src: src}
}

// client returns an HTTPS client presenting cert (nil: none) and recording
// the fingerprint of the server certificate.
func tlsClient(cert *tls.Certificate, served *string) *http.Client {
	cfg := &tls.Config{InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
		if served != nil && len(cs.PeerCertificates) > 0 {
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			*served = hex.EncodeToString(sum[:])
		}
		return nil
	}}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, Timeout: 5 * time.Second}
}

func (e *tlsEnv) call(t *testing.T, c *http.Client, method, path, token string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, e.url+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(raw) > 0 {
		json.Unmarshal(raw, &out)
	}
	return resp.StatusCode, out
}

func features(m map[string]any) []string {
	var out []string
	for _, f := range m["features"].([]any) {
		out = append(out, f.(string))
	}
	return out
}

func TestSunshinePairingTLS(t *testing.T) {
	f := newSunshineFixture(t)
	e := newTLSEnv(t, f, tlscert.SunshineAuto, f.key)

	// The certificate served is Sunshine's, and /v1/info says so.
	var served string
	anon := tlsClient(nil, &served)
	code, info := e.call(t, anon, "GET", "/v1/info", "")
	if code != 200 || served != f.serverFP || info["fingerprint"] != f.serverFP || info["tls_source"] != "sunshine" {
		t.Fatalf("info: %d served=%s %v", code, served, info)
	}
	if !slices.Contains(features(info), FeatureSunshinePairing) || info["paired"] != false {
		t.Fatalf("features/paired: %v", info)
	}

	// Paired in Sunshine: authenticated by its client certificate, no token.
	paired := tlsClient(&f.client, nil)
	code, me := e.call(t, paired, "GET", "/v1/me", "")
	dev, _ := me["device"].(map[string]any)
	if code != 200 || me["auth"] != "sunshine" || dev["id"] != "sunshine:7BFBC224" || dev["name"] != "iPhone" {
		t.Fatalf("me (sunshine): %d %v", code, me)
	}
	if code, _ := e.call(t, paired, "GET", "/v1/games", ""); code != 200 {
		t.Fatalf("games with the Sunshine certificate: %d", code)
	}
	if _, info := e.call(t, paired, "GET", "/v1/info", ""); info["paired"] != true {
		t.Fatalf("info.paired with the Sunshine certificate: %v", info["paired"])
	}
	// Rights of a device, not of the web UI.
	if code, _ := e.call(t, paired, "GET", "/v1/manage/clients", ""); code != 401 && code != 404 {
		t.Fatalf("manage with a device certificate: %d", code)
	}
	// Unpairing happens in Sunshine.
	if code, body := e.call(t, paired, "DELETE", "/v1/pair", ""); code != 409 || errCode(body) != "sunshine_paired" {
		t.Fatalf("DELETE /v1/pair: %d %v", code, body)
	}

	// Unknown certificate: ignored, so 401 without a token...
	stranger := tlsClient(&f.stranger, nil)
	if code, _ := e.call(t, stranger, "GET", "/v1/me", ""); code != 401 {
		t.Fatalf("unknown certificate: %d", code)
	}
	// ...and bearer tokens still work, with or without a certificate.
	token := e.pair(t)
	if code, me := e.call(t, stranger, "GET", "/v1/me", token); code != 200 || me["auth"] != "token" {
		t.Fatalf("unknown certificate + token: %d %v", code, me)
	}
	if code, me := e.call(t, anon, "GET", "/v1/me", token); code != 200 || me["auth"] != "token" {
		t.Fatalf("token without certificate: %d %v", code, me)
	}
	if code, _ := e.call(t, anon, "GET", "/v1/me", ""); code != 401 {
		t.Fatalf("nothing: %d", code)
	}

	// Device lists show Sunshine devices apart, read-only.
	code, body := e.do(t, "GET", "/v1/admin/clients", "", "", "X-Sunlight-Admin", e.admin)
	devs, _ := body["sunshine_devices"].([]any)
	if code != 200 || len(devs) != 1 || devs[0].(map[string]any)["read_only"] != true || devs[0].(map[string]any)["name"] != "iPhone" {
		t.Fatalf("admin clients: %d %v", code, body)
	}
	if code, body := e.do(t, "DELETE", "/v1/admin/clients/sunshine:7BFBC224", "", "", "X-Sunlight-Admin", e.admin); code != 409 || errCode(body) != "sunshine_paired" {
		t.Fatalf("revoke a Sunshine device: %d %v", code, body)
	}
}

// A device unpaired in Sunshine is refused at once and its SSE stream closed.
func TestSunshineUnpairClosesStream(t *testing.T) {
	f := newSunshineFixture(t)
	e := newTLSEnv(t, f, tlscert.SunshineOn, f.key)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.devices.Run(ctx, 20*time.Millisecond)

	paired := tlsClient(&f.client, nil)
	req, _ := http.NewRequest("GET", e.url+"/v1/events", nil)
	resp, err := paired.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("events: %d", resp.StatusCode)
	}
	rd := bufio.NewReader(resp.Body)
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "event: snapshot") {
			break
		}
	}

	f.writeState(t, false) // unpaired in Sunshine's web UI
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, rd)
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("event stream still open after the device was unpaired in Sunshine")
	}
	if code, _ := e.call(t, tlsClient(&f.client, nil), "GET", "/v1/me", ""); code != 401 {
		t.Fatalf("unpaired device: %d", code)
	}
	if _, info := e.call(t, tlsClient(nil, nil), "GET", "/v1/info", ""); !slices.Contains(features(info), FeatureSunshinePairing) {
		t.Fatal("feature must stay while the state file is readable (even with no device)")
	}
}

// auto falls back to Sunlight's own certificate when Sunshine's key cannot
// be read; Sunshine pairing is then not offered.
func TestSunshineAutoFallback(t *testing.T) {
	f := newSunshineFixture(t)
	e := newTLSEnv(t, f, tlscert.SunshineAuto, filepath.Join(f.dir, "missing-key.pem"))
	var served string
	code, info := e.call(t, tlsClient(nil, &served), "GET", "/v1/info", "")
	if code != 200 || info["tls_source"] != "sunlight" || served == f.serverFP || info["fingerprint"] != served {
		t.Fatalf("fallback: %d served=%s %v", code, served, info)
	}
	if slices.Contains(features(info), FeatureSunshinePairing) {
		t.Fatal("sunshine_pairing offered with Sunlight's own certificate")
	}
}

// The old sunshine_state.json format (devices[].certs[]) authenticates too.
func TestSunshineOldStateFormat(t *testing.T) {
	f := newSunshineFixture(t)
	b, _ := json.Marshal(map[string]any{"root": map[string]any{"uniqueid": "AB",
		"devices": []map[string]any{{"uniqueid": "0123456789ABCDEF", "certs": []string{f.clientPEM}}}}})
	os.WriteFile(f.state, b, 0o600)
	e := newTLSEnv(t, f, tlscert.SunshineOn, f.key)
	code, me := e.call(t, tlsClient(&f.client, nil), "GET", "/v1/me", "")
	dev, _ := me["device"].(map[string]any)
	id, _ := dev["id"].(string)
	if code != 200 || me["auth"] != "sunshine" || !strings.HasPrefix(id, "sunshine:legacy-") {
		t.Fatalf("old format: %d %v", code, me)
	}
}
