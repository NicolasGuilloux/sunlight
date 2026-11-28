package provider

import (
	"reflect"
	"testing"
)

func TestParseSunshineEnv(t *testing.T) {
	vars := SunshineVars([]string{
		"PATH=/usr/bin", "SUNSHINE_APP_ID=3", "SUNSHINE_APP_NAME=Sunlight",
		"SUNSHINE_CLIENT_WIDTH=1920", "SUNSHINE_CLIENT_HEIGHT=1080", "SUNSHINE_CLIENT_FPS=60",
		"SUNSHINE_CLIENT_HDR=true", "SUNSHINE_CLIENT_AUDIO_CONFIGURATION=5.1", "SUNSHINE_CLIENT_HOST_AUDIO=false",
	})
	if _, ok := vars["PATH"]; ok || len(vars) != 8 {
		t.Fatalf("vars %v", vars)
	}
	e := ParseSunshineEnv(vars)
	if e.Width != 1920 || e.Height != 1080 || e.FPS != 60 || !e.HDR || e.HostAudio || e.AudioConfiguration != "5.1" || e.AppName != "Sunlight" {
		t.Errorf("env %+v", e)
	}
	if empty := ParseSunshineEnv(nil); empty.Vars != nil || empty.Width != 0 {
		t.Errorf("empty env %+v", empty)
	}
}

func TestExpandArgs(t *testing.T) {
	env := SunshineEnv{Width: 2560, Height: 1440, FPS: 120, HDR: true}
	for tmpl, want := range map[string][]string{
		"":                                      nil,
		"-fullscreen -w {width} -h {height}":    {"-fullscreen", "-w", "2560", "-h", "1440"},
		"--resolution={resolution} --hdr={hdr}": {"--resolution=2560x1440", "--hdr=1"},
		`-title "My game {fps}" -x '{a b}'`:     {"-title", "My game 120", "-x", "{a b}"},
		"-config {appid}.cfg":                   {"-config", "570.cfg"},
	} {
		if got := ExpandArgs(tmpl, env, map[string]string{"appid": "570"}); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, want %q", tmpl, got, want)
		}
	}
	// No stream (launch outside Sunshine): flags with unknown values vanish.
	got := ExpandArgs("-fullscreen -w {width} -h {height} --fps={fps}", SunshineEnv{}, nil)
	if want := []string{"-fullscreen"}; !reflect.DeepEqual(got, want) {
		t.Errorf("no stream: %q", got)
	}
}

func TestSplitArgs(t *testing.T) {
	for in, want := range map[string][]string{
		`a  b	c`:             {"a", "b", "c"},
		`"a b" 'c d' e"f g"`: {"a b", "c d", "ef g"},
		`"say \"hi\"" ''`:    {`say "hi"`, ""},
		`  `:                 nil,
	} {
		if got := SplitArgs(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
