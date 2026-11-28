package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
)

// adminClient talks to the running service through the loopback admin API
// described by <data-dir>/admin.json.
type adminClient struct {
	url, token string
	http       *http.Client
}

func newAdminClient(args []string) (*adminClient, []string, error) {
	var dataDir string
	f := newFlags("admin")
	f.String(&dataDir, "data-dir", defaultDataDir(), "data directory of the running service")
	if err := f.Parse(hoistFlags(args)); err != nil {
		return nil, nil, err
	}
	b, err := os.ReadFile(filepath.Join(dataDir, "admin.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("sunlight does not seem to run with data dir %s (no admin.json); pass --data-dir", dataDir)
		}
		return nil, nil, err
	}
	var af adminFile
	if err := json.Unmarshal(b, &af); err != nil {
		return nil, nil, err
	}
	return &adminClient{url: af.URL, token: af.Token, http: &http.Client{Timeout: 10 * time.Second}}, f.Args(), nil
}

func (c *adminClient) do(method, path string, body any, out any) error {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, c.url+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("X-Sunlight-Admin", c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the running service: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct{ Message string } `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			return errors.New(e.Error.Message)
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func runPair(args []string) error {
	c, rest, err := newAdminClient(args)
	if err != nil {
		return err
	}
	sub := "list"
	if len(rest) > 0 {
		sub, rest = rest[0], rest[1:]
	}
	switch sub {
	case "list":
		var resp struct {
			Pairings []struct {
				ID, Name, Addr string
				CreatedAt      time.Time `json:"created_at"`
				ExpiresAt      time.Time `json:"expires_at"`
			} `json:"pairings"`
		}
		if err := c.do("GET", "/v1/admin/pairings", nil, &resp); err != nil {
			return err
		}
		if len(resp.Pairings) == 0 {
			fmt.Println("No pending pairing request. Start pairing from Moonshine first.")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tDEVICE\tADDRESS\tEXPIRES")
		for _, p := range resp.Pairings {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.ID, p.Name, p.Addr, time.Until(p.ExpiresAt).Round(time.Second))
		}
		tw.Flush()
		fmt.Println("\nApprove with: sunlight pair approve <PIN shown on the device>")
		return nil
	case "approve":
		if len(rest) < 1 {
			return errors.New("usage: sunlight pair approve <PIN> [id]")
		}
		body := map[string]string{"pin": rest[0]}
		if len(rest) > 1 {
			body["id"] = rest[1]
		}
		var client struct{ ID, Name string }
		if err := c.do("POST", "/v1/admin/pairings/approve", body, &client); err != nil {
			return err
		}
		fmt.Printf("Paired %q (client id %s).\n", client.Name, client.ID)
		return nil
	case "deny":
		if len(rest) != 1 {
			return errors.New("usage: sunlight pair deny <id>")
		}
		return c.do("POST", "/v1/admin/pairings/"+rest[0]+"/deny", nil, nil)
	default:
		return fmt.Errorf("unknown pair command %q (list, approve, deny)", sub)
	}
}

func runClients(args []string) error {
	c, rest, err := newAdminClient(args)
	if err != nil {
		return err
	}
	sub := "list"
	if len(rest) > 0 {
		sub, rest = rest[0], rest[1:]
	}
	switch sub {
	case "list":
		var resp struct {
			Clients []struct {
				ID, Name, Addr string
				CreatedAt      time.Time `json:"created_at"`
				LastSeen       time.Time `json:"last_seen"`
			} `json:"clients"`
			Sunshine []struct {
				ID, Name string
				Enabled  bool
			} `json:"sunshine_devices"`
		}
		if err := c.do("GET", "/v1/admin/clients", nil, &resp); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tDEVICE\tPAIRED FROM\tPAIRED\tLAST SEEN")
		for _, cl := range resp.Clients {
			seen := "-"
			if !cl.LastSeen.IsZero() {
				seen = cl.LastSeen.Local().Format(time.DateTime)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", cl.ID, cl.Name, cl.Addr, cl.CreatedAt.Local().Format(time.DateTime), seen)
		}
		// Paired in Sunshine (Moonlight): read-only, unpair them in Sunshine.
		for _, d := range resp.Sunshine {
			state := "Sunshine pairing"
			if !d.Enabled {
				state = "Sunshine pairing (disabled)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", d.ID, d.Name, state, "-", "-")
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if len(resp.Sunshine) > 0 {
			fmt.Println("\nsunshine:... devices are paired in Sunshine: unpair them in Sunshine's web UI.")
		}
		return nil
	case "revoke":
		if len(rest) != 1 {
			return errors.New("usage: sunlight clients revoke <id>")
		}
		if err := c.do("DELETE", "/v1/admin/clients/"+rest[0], nil, nil); err != nil {
			return err
		}
		fmt.Println("Revoked.")
		return nil
	default:
		return fmt.Errorf("unknown clients command %q (list, revoke)", sub)
	}
}

// hoistFlags moves flags (and their values) before positional arguments so
// "sunlight pair approve 1234 --data-dir /data" works like the flag-first form.
// All admin flags take a value.
func hoistFlags(args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && a != "-h" && a != "--help" && i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

// runWeb manages the web UI password through the local admin API.
func runWeb(args []string) error {
	c, rest, err := newAdminClient(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return errors.New("usage: sunlight web reset-password | set-password")
	}
	switch rest[0] {
	case "reset-password":
		var out struct {
			Password string `json:"password"`
		}
		if err := c.do("POST", "/v1/admin/web/password", map[string]string{}, &out); err != nil {
			return err
		}
		fmt.Println("new web UI password:", out.Password)
		return nil
	case "set-password":
		fmt.Fprint(os.Stderr, "new web UI password (8 characters or more): ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return err
		}
		pw := strings.TrimRight(line, "\r\n")
		if err := c.do("POST", "/v1/admin/web/password", map[string]string{"password": pw}, nil); err != nil {
			return err
		}
		fmt.Println("web UI password changed; every web session was closed")
		return nil
	}
	return fmt.Errorf("unknown web command %q", rest[0])
}
