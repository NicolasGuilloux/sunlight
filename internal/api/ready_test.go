package api

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/display"
	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
	"github.com/NicolasGuilloux/sunlight/internal/overrides"
	"github.com/NicolasGuilloux/sunlight/internal/provider"
	"github.com/NicolasGuilloux/sunlight/internal/ready"
)

// screenDisplay is a display.Display showing a fixed image.
type screenDisplay struct{ img image.Image }

func (d *screenDisplay) Windows(display.Query) (display.State, error) { return display.None, nil }
func (d *screenDisplay) Capture(r imgmatch.Region) (image.Image, error) {
	return ready.Crop(d.img, r), nil
}
func (d *screenDisplay) Close() error { return nil }

func titleScreen(w, h int, ok bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(20 + 50*x/w)
			if ok && y > h/8 && y < h/4 && x > w/4 && x < 3*w/4 {
				v = 240 // the logo on the title screen
			}
			if ok && y > h/6 && y < h/5 && (x/(w/40))%2 == 0 {
				v = 5
			}
			img.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return img
}

func TestReadySettings(t *testing.T) {
	e, _ := newWebEnv(t)
	store, err := overrides.Open(filepath.Join(t.TempDir(), "overrides.json"))
	if err != nil {
		t.Fatal(err)
	}
	refs := &ready.Store{Dir: t.TempDir()}
	screen := &screenDisplay{img: titleScreen(1920, 1080, true)}
	e.server.Overrides, e.server.Providers.Overrides, e.server.Providers.Readies = store, store, store
	e.server.Providers.PrepareReady = refs.Prepare
	e.server.Ready = refs
	e.server.OpenDisplay = func() (display.Display, error) { return screen, nil }
	e.rebuild(t)
	cookie, csrf := webLogin(t, e)
	ck := "sunlight_session=" + cookie
	web := []string{"Cookie", ck, "X-Sunlight-CSRF", csrf}

	code, body := e.do(t, "GET", "/v1/manage/games/steam/570/ready", "", "", "Cookie", ck)
	if code != 200 || body["override"] != nil || body["timeout_seconds"] != float64(120) {
		t.Fatalf("get: %d %v", code, body)
	}
	if p := body["effective"].(map[string]any)["probes"].([]any); len(p) != 1 || p[0].(map[string]any)["type"] != "fullscreen" {
		t.Fatalf("effective: %v", body["effective"])
	}
	// Device tokens cannot change it.
	if code, _ := e.do(t, "GET", "/v1/manage/games/steam/570/ready", e.pair(t), ""); code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Errorf("device token: %d", code)
	}

	// Grab the display, crop the logo, save it as the reference.
	code, body = e.do(t, "POST", "/v1/manage/ready/grab", "", "", web...)
	if code != 200 || body["width"] != float64(1920) || !strings.HasPrefix(body["image"].(string), "data:image/png;base64,") {
		t.Fatalf("grab: %d %v", code, body["width"])
	}
	gid := body["grab_id"].(string)
	code, body = e.do(t, "POST", "/v1/manage/games/steam/570/ready/reference", "",
		`{"grab_id":"`+gid+`","region":{"x":0.2,"y":0.1,"w":0.6,"h":0.2}}`, web...)
	if code != 200 {
		t.Fatalf("reference: %d %v", code, body)
	}
	name := body["image"].(string)
	if code, _ := e.do(t, "POST", "/v1/manage/games/steam/570/ready/reference", "", `{"grab_id":"nope","region":{}}`, web...); code != http.StatusNotFound {
		t.Errorf("unknown grab: %d", code)
	}
	resp, err := http.DefaultClient.Do(func() *http.Request {
		r, _ := http.NewRequest("GET", e.srv.URL+"/v1/manage/ready/images/"+name, nil)
		r.Header.Set("Cookie", ck)
		return r
	}())
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("image: %v %v", resp, err)
	}
	resp.Body.Close()

	cfg := `{"timeout_seconds":300,"probes":[{"type":"image","image":"` + name + `","region":{"x":0.2,"y":0.1,"w":0.6,"h":0.2},"threshold":0.9}]}`
	// Test before saving: the title screen is on the display.
	code, body = e.do(t, "POST", "/v1/manage/games/steam/570/ready/test", "", cfg, web...)
	pr := body["probes"].([]any)[0].(map[string]any)
	if code != 200 || pr["matched"] != true || pr["score"].(float64) < 0.99 {
		t.Fatalf("test: %d %v", code, body)
	}
	code, body = e.do(t, "PUT", "/v1/manage/games/steam/570/ready", "", cfg, web...)
	if code != 200 || body["override"] == nil || body["timeout_seconds"] != float64(300) {
		t.Fatalf("put: %d %v", code, body)
	}
	// Another screen: the saved configuration no longer matches.
	screen.img = titleScreen(1920, 1080, false)
	_, body = e.do(t, "POST", "/v1/manage/games/steam/570/ready/test", "", "", web...)
	if pr := body["probes"].([]any)[0].(map[string]any); pr["matched"] != false {
		t.Errorf("test on another screen: %v", body)
	}

	// The launch plan carries the template.
	plan, err := e.server.Providers.Plan(context.Background(), "steam", "570", provider.SunshineEnv{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Ready.TimeoutSeconds != 300 || plan.Ready.Probes[0].Template == nil || !plan.Ready.Probes[0].Template.Valid() {
		t.Fatalf("plan ready %+v", plan.Ready)
	}
	if store.Ready("steam", "570").Probes[0].Template != nil {
		t.Error("template stored in overrides.json")
	}

	// Invalid configurations and unknown images are refused.
	for _, bad := range []string{
		`{"probes":[{"type":"image","image":"missing.png"}]}`,
		`{"probes":[{"type":"log","path":"/x"}]}`,
		`{"match":"most"}`,
		`{"probes":[{"type":"image","image":"../../etc/passwd.png"}]}`,
	} {
		if code, body := e.do(t, "PUT", "/v1/manage/games/steam/570/ready", "", bad, web...); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v", bad, code, body)
		}
	}
	if code, _ := e.do(t, "PUT", "/v1/manage/games/steam/nope/ready", "", `{}`, web...); code != http.StatusNotFound {
		t.Errorf("unknown game: %d", code)
	}
	// Back to the default.
	code, body = e.do(t, "DELETE", "/v1/manage/games/steam/570/ready", "", "", web...)
	if code != 200 || body["override"] != nil {
		t.Fatalf("delete: %d %v", code, body)
	}
}

func TestReadyUploadAndNoDisplay(t *testing.T) {
	e, _ := newWebEnv(t)
	store, _ := overrides.Open(filepath.Join(t.TempDir(), "overrides.json"))
	e.server.Overrides, e.server.Ready = store, &ready.Store{Dir: t.TempDir()}
	e.server.OpenDisplay = func() (display.Display, error) { return nil, errors.New("no X server") }
	e.rebuild(t)
	cookie, csrf := webLogin(t, e)
	web := []string{"Cookie", "sunlight_session=" + cookie, "X-Sunlight-CSRF", csrf}
	if code, body := e.do(t, "POST", "/v1/manage/ready/grab", "", "", web...); code != http.StatusConflict || !strings.Contains(body["error"].(map[string]any)["message"].(string), "no X server") {
		t.Errorf("grab without display: %d %v", code, body)
	}
	var buf bytes.Buffer
	png.Encode(&buf, titleScreen(800, 600, true))
	code, body := e.do(t, "POST", "/v1/manage/ready/upload", "", buf.String(), append(web, "Content-Type", "image/png")...)
	if code != 200 || body["width"] != float64(800) {
		t.Fatalf("upload: %d %v", code, body["width"])
	}
	code, body = e.do(t, "POST", "/v1/manage/games/steam/570/ready/reference", "", `{"grab_id":"`+body["grab_id"].(string)+`","region":{"x":0,"y":0,"w":0.5,"h":0.5}}`, web...)
	if code != 200 {
		t.Fatalf("reference: %d %v", code, body)
	}
	cfg := `{"probes":[{"type":"image","image":"` + body["image"].(string) + `"},{"type":"window","owner":"any","title":"x"},{"type":"fullscreen"}]}`
	_, body = e.do(t, "POST", "/v1/manage/games/steam/570/ready/test", "", cfg, web...)
	ps := body["probes"].([]any)
	if body["display"] != false || ps[0].(map[string]any)["error"] != "no X server" || ps[1].(map[string]any)["error"] != "no X server" ||
		!strings.Contains(ps[2].(map[string]any)["note"].(string), "during a launch") {
		t.Errorf("test without display: %v", body)
	}
	if code, _ := e.do(t, "POST", "/v1/manage/ready/upload", "", "not an image", web...); code != http.StatusBadRequest {
		t.Errorf("bad upload: %d", code)
	}
}
