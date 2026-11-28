package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const mcpUsage = `Usage: sunlight mcp [flags]

Serves Sunlight's MCP tools over stdio, for AI assistants that start MCP
servers as commands (Claude Code, Claude Desktop, Cursor...).

On the gaming PC (or over SSH), it uses the running server's local admin API:
  sunlight mcp
  claude mcp add sunlight -- ssh user@pc sunlight mcp

From another machine, with a token created in the web UI (Settings > AI
assistants); the certificate is checked against its fingerprint:
  sunlight mcp --url https://pc:47900 --token slmcp_... --fingerprint <sha256>

Most clients can skip this command and speak Streamable HTTP to the plain
HTTP endpoint, with the same token:
  claude mcp add --transport http sunlight http://pc:47901/mcp \
    --header "Authorization: Bearer slmcp_..."
Clients that trust the certificate can also use https://pc:47900/mcp.

Flags:
`

type mcpBridge struct {
	dataDir     string
	url         string
	token       string
	fingerprint string
	http        *http.Client
}

func runMCP(args []string) error {
	var b mcpBridge
	f := newFlags("mcp")
	f.String(&b.dataDir, "data-dir", defaultDataDir(), "data directory of the local server (local mode)")
	f.String(&b.url, "url", "", "remote server, https://pc:47900 (remote mode)")
	f.String(&b.token, "mcp-token", "", "MCP token for the remote server")
	f.String(&b.fingerprint, "fingerprint", "", "SHA-256 fingerprint of the remote server certificate (shown in the web UI)")
	f.Usage = func() { fmt.Fprint(os.Stderr, mcpUsage); f.PrintDefaults() }
	// --token is the natural spelling; keep the env var distinct from others.
	args = renameFlag(args, "--token", "--mcp-token")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flagHelp) {
			return nil
		}
		return err
	}
	if b.url != "" {
		if b.token == "" {
			return errors.New("--token is required with --url")
		}
		fp := strings.ToLower(strings.NewReplacer(":", "", " ", "").Replace(b.fingerprint))
		if len(fp) != 64 {
			return errors.New("--fingerprint (64 hex digits, see the web UI) is required with --url: the certificate is self-signed")
		}
		b.http = pinnedHTTPClient(fp)
	} else {
		b.http = &http.Client{Timeout: 2 * time.Minute}
	}
	return b.serve(os.Stdin, os.Stdout)
}

// renameFlag maps an alias to the real flag name.
func renameFlag(args []string, from, to string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		switch {
		case a == from || a == "-"+strings.TrimLeft(from, "-"):
			a = to
		case strings.HasPrefix(a, from+"="):
			a = to + a[len(from):]
		}
		out[i] = a
	}
	return out
}

func (b *mcpBridge) serve(in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 1<<20)
	w := bufio.NewWriter(out)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			if resp := b.forward(bytes.TrimSpace(line)); resp != nil {
				w.Write(resp)
				w.WriteByte('\n')
				w.Flush()
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// forward posts one message and returns the response line, or nil for a
// notification. Failures become JSON-RPC errors so the client never hangs.
func (b *mcpBridge) forward(msg []byte) []byte {
	resp, err := b.post(msg)
	if err == nil {
		return resp
	}
	fmt.Fprintln(os.Stderr, "sunlight mcp:", err)
	var req struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(msg, &req) != nil || len(req.ID) == 0 {
		return nil
	}
	e, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID,
		"error": map[string]any{"code": -32603, "message": err.Error()}})
	return e
}

func (b *mcpBridge) post(msg []byte) ([]byte, error) {
	var url string
	header := http.Header{}
	if b.url != "" {
		url = strings.TrimRight(b.url, "/") + "/mcp"
		header.Set("Authorization", "Bearer "+b.token)
	} else {
		// Read admin.json each time: it changes when the server restarts.
		raw, err := os.ReadFile(filepath.Join(b.dataDir, "admin.json"))
		if err != nil {
			return nil, fmt.Errorf("the sunlight server does not seem to run with data dir %s: %w", b.dataDir, err)
		}
		var af adminFile
		if err := json.Unmarshal(raw, &af); err != nil {
			return nil, err
		}
		url = af.URL + "/v1/admin/mcp"
		header.Set("X-Sunlight-Admin", af.Token)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(msg))
	if err != nil {
		return nil, err
	}
	req.Header = header
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := b.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach the sunlight server: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusAccepted:
		return nil, nil
	case resp.StatusCode >= 300:
		var e struct {
			Error struct{ Message string } `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
			return nil, errors.New(e.Error.Message)
		}
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return bytes.TrimSpace(body), nil
}

// pinnedHTTPClient accepts only the certificate whose SHA-256 is fp (the
// server certificate is self-signed).
func pinnedHTTPClient(fp string) *http.Client {
	return &http.Client{Timeout: 2 * time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, // replaced by the fingerprint check
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("no certificate")
			}
			sum := sha256.Sum256(raw[0])
			if hex.EncodeToString(sum[:]) != fp {
				return errors.New("certificate fingerprint mismatch")
			}
			return nil
		},
	}}}
}
