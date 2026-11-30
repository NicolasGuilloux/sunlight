package api

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
	"github.com/NicolasGuilloux/sunlight/internal/i18n"
	"github.com/NicolasGuilloux/sunlight/internal/prompt"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

const (
	hintEN = "Steam restarts to start the install as soon as no game or stream is running (a Moonlight client is streaming from Sunshine)."
	hintFR = "Steam redémarrera pour lancer l'installation dès qu'aucun jeu ni stream ne sera en cours (un client Moonlight est en stream sur Sunshine)."
)

func waitingDownload() provider.Download {
	d := provider.Download{Provider: "steam", ID: "620", Name: "Portal 2", State: provider.StateRequested}
	d.SetHint(i18n.New(i18n.SteamRestartWaiting, i18n.New(i18n.BusyStreaming)))
	return d
}

// Hints and prompts follow the client's language (lang=, Accept-Language,
// then --language); hint_code and the other fields do not change.
func TestTextsInTheClientLanguage(t *testing.T) {
	e := newEnvWith(t, func(s *Server) {
		withPrompts(s)
		s.Language = "fr"
	})
	e.store.downloads = []provider.Download{waitingDownload()}
	tok := e.pair(t)
	hint := func(hdr ...string) (string, any) {
		t.Helper()
		path := "/v1/downloads"
		if len(hdr) == 1 {
			path, hdr = path+"?lang="+hdr[0], nil
		}
		code, body := e.do(t, "GET", path, tok, "", hdr...)
		dl := body["downloads"].([]any)
		if code != 200 || len(dl) != 1 {
			t.Fatalf("downloads %d %v", code, body)
		}
		d := dl[0].(map[string]any)
		return d["hint"].(string), d["hint_code"]
	}
	for _, c := range []struct {
		name string
		hdr  []string
		want string
	}{
		{"server default", nil, hintFR},
		{"accept-language", []string{"Accept-Language", "en-US,en;q=0.9"}, hintEN},
		{"first supported", []string{"Accept-Language", "de-DE, en;q=0.5"}, hintEN},
		{"unsupported only", []string{"Accept-Language", "de-DE"}, hintFR},
		{"query", []string{"en"}, hintEN},
	} {
		if got, code := hint(c.hdr...); got != c.want || code != i18n.SteamRestartWaiting {
			t.Errorf("%s: %q %v", c.name, got, code)
		}
	}
	// lang= wins over Accept-Language.
	code, body := e.do(t, "GET", "/v1/downloads?lang=fr", tok, "", "Accept-Language", "en")
	if got := body["downloads"].([]any)[0].(map[string]any)["hint"]; code != 200 || got != hintFR {
		t.Errorf("query over header: %v", got)
	}

	tk, err := e.server.Prompts.Open(prompt.Prompt{Provider: "steam", GameID: "620", GameName: "Portal 2",
		TitleText: i18n.New(i18n.SteamPromptWhere, "Portal 2").Ptr(),
		Options:   []prompt.Option{{ID: "/games", Label: "/games", DetailText: i18n.New(i18n.SteamPromptFree, i18n.Bytes(412<<30)).Ptr()}}})
	if err != nil {
		t.Fatal(err)
	}
	for lang, want := range map[string][2]string{"en": {"Where to install Portal 2?", "412 GB free"}, "fr-FR": {"Où installer Portal 2 ?", "412 Go libres"}} {
		_, p := e.do(t, "GET", "/v1/prompts/"+tk.ID(), tok, "", "Accept-Language", lang)
		o := p["options"].([]any)[0].(map[string]any)
		if p["title"] != want[0] || o["detail"] != want[1] || o["label"] != "/games" {
			t.Errorf("%s: prompt %v", lang, p)
		}
		_, l := e.do(t, "GET", "/v1/prompts", tok, "", "Accept-Language", lang)
		if got := l["prompts"].([]any)[0].(map[string]any)["title"]; got != want[0] {
			t.Errorf("%s: list title %v", lang, got)
		}
	}

	// The event stream: snapshot and events in the subscriber's language.
	req, _ := http.NewRequest("GET", e.srv.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept-Language", "en")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	r := bufio.NewReader(resp.Body)
	next := func() (string, string) {
		var typ, data string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			line = strings.TrimRight(line, "\n")
			switch {
			case strings.HasPrefix(line, "event: "):
				typ = line[7:]
			case strings.HasPrefix(line, "data: "):
				data = line[6:]
			case line == "" && typ != "":
				return typ, data
			}
		}
	}
	if typ, data := next(); typ != "snapshot" || !strings.Contains(data, hintEN) || !strings.Contains(data, "Where to install Portal 2?") {
		t.Fatalf("snapshot %s %s", typ, data)
	}
	for e.broker.Subscribers() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	att := provider.Download{Provider: "steam", ID: "620", Name: "Portal 2", State: provider.StateUninstalling}
	att.SetHint(i18n.New(i18n.SteamAttentionDialog))
	e.broker.Publish(events.InstallAttention, att)
	if typ, data := next(); typ != events.InstallAttention || !strings.Contains(data, `"hint":"No reaction from Steam yet`) || !strings.Contains(data, `"hint_code":"steam.attention_dialog"`) {
		t.Fatalf("event %s %s", typ, data)
	}
	if fr := att.Localized("fr").Hint; !strings.HasPrefix(fr, "Pas encore de réaction de Steam") {
		t.Errorf("french attention %q", fr)
	}
}
