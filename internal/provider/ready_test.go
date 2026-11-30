package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/imgmatch"
)

func TestReadyConfigEffective(t *testing.T) {
	e := ReadyConfig{}.Effective()
	if e.Match != "any" || e.DebounceMS != 750 || len(e.Probes) != 1 || e.Probes[0].Type != "fullscreen" || e.Probes[0].Owner != "game" {
		t.Errorf("default %+v", e)
	}
	e = ReadyConfig{Probes: []ReadyProbe{{Type: "image", Image: "a.png"}}}.Effective()
	if e.Probes[0].Threshold != 0.9 {
		t.Errorf("image threshold %+v", e.Probes[0])
	}
	if e := (ReadyConfig{Immediate: true}).Effective(); len(e.Probes) != 0 {
		t.Errorf("immediate %+v", e)
	}
	if !(ReadyConfig{}).Empty() || (ReadyConfig{TimeoutSeconds: 3}).Empty() {
		t.Error("Empty")
	}
}

func TestReadyConfigValidate(t *testing.T) {
	ok := []ReadyConfig{
		{},
		{Immediate: true},
		{Match: "all", TimeoutSeconds: 300, DebounceMS: 1000, Probes: []ReadyProbe{
			{Type: "fullscreen", Title: "^Zelda"},
			{Type: "window", Owner: "any", Title: "Big Picture"},
			{Type: "image", Image: "zelda.png", Region: &imgmatch.Region{X: 0.1, Y: 0.1, W: 0.5, H: 0.2}, Threshold: 0.85},
			{Type: "log", Path: "~/.local/share/emu/log.txt", Pattern: `Boot (finished|done)`},
			{Type: "command", Command: "pgrep -f game.exe", IntervalMS: 2000},
		}},
	}
	for i, c := range ok {
		if err := c.Validate(); err != nil {
			t.Errorf("%d: %v", i, err)
		}
	}
	bad := map[string]ReadyConfig{
		"match":      {Match: "some"},
		"timeout":    {TimeoutSeconds: 99999},
		"immediate":  {Immediate: true, Probes: []ReadyProbe{{Type: "fullscreen"}}},
		"type":       {Probes: []ReadyProbe{{Type: "sound"}}},
		"title":      {Probes: []ReadyProbe{{Type: "window", Title: "("}}},
		"owner":      {Probes: []ReadyProbe{{Type: "fullscreen", Owner: "any"}}},
		"image":      {Probes: []ReadyProbe{{Type: "image"}}},
		"threshold":  {Probes: []ReadyProbe{{Type: "image", Image: "a.png", Threshold: 2}}},
		"region":     {Probes: []ReadyProbe{{Type: "image", Image: "a.png", Region: &imgmatch.Region{X: 0.8, W: 0.5, H: 0.5}}}},
		"pattern":    {Probes: []ReadyProbe{{Type: "log", Path: "/x"}}},
		"command":    {Probes: []ReadyProbe{{Type: "command"}}},
		"template":   {Probes: []ReadyProbe{{Type: "image", Image: "a.png", Template: &imgmatch.Gray{}}}},
		"interval":   {Probes: []ReadyProbe{{Type: "log", Path: "/x", Pattern: "x", IntervalMS: -1}}},
		"too many":   {Probes: make([]ReadyProbe, 9)},
		"debounce_m": {DebounceMS: -5},
	}
	for name, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	err := ReadyConfig{Probes: []ReadyProbe{{Type: "log", Path: "/x"}}}.Validate()
	if err == nil || !strings.Contains(err.Error(), "probes[0] (log)") {
		t.Errorf("error names the probe: %v", err)
	}
}

type readyProvider struct {
	metaProvider
	def ReadyConfig
}

func (p *readyProvider) LaunchPlan(_ context.Context, id string, _ SunshineEnv) (LaunchPlan, error) {
	return LaunchPlan{Name: id, Command: []string{"run"}, Ready: p.def}, nil
}
func (p *readyProvider) ReadyDefault(context.Context, string) (ReadyConfig, error) { return p.def, nil }

type readyMap map[string]*ReadyConfig

func (m readyMap) Ready(p, id string) *ReadyConfig { return m[p+"/"+id] }

func TestRegistryReadyOverrideAndPrepare(t *testing.T) {
	def := ReadyConfig{Probes: []ReadyProbe{{Type: "log", Path: "/l", Pattern: "x"}}}
	p := &readyProvider{metaProvider: metaProvider{testProvider{id: "emu", games: []Game{{Provider: "emu", ID: "a", Name: "A"}, {Provider: "emu", ID: "b", Name: "B"}}}}, def: def}
	r, err := NewRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	ov := &ReadyConfig{Probes: []ReadyProbe{{Type: "image", Image: "a.png"}}}
	r.Readies = readyMap{"emu/a": ov}
	prepared := 0
	r.PrepareReady = func(plan *LaunchPlan) {
		prepared++
		for i := range plan.Ready.Probes {
			if plan.Ready.Probes[i].Type == "image" {
				plan.Ready.Probes[i].Template = &imgmatch.Gray{W: 1, H: 1, Pix: []byte{9}}
			}
		}
	}
	ctx := context.Background()
	plan, err := r.Plan(ctx, "emu", "a", SunshineEnv{})
	if err != nil || plan.Ready.Probes[0].Type != "image" || plan.Ready.Probes[0].Template == nil || prepared != 1 {
		t.Fatalf("override: %+v %v", plan.Ready, err)
	}
	if ov.Probes[0].Template != nil {
		t.Error("PrepareReady changed the stored override")
	}
	plan, _ = r.Plan(ctx, "emu", "b", SunshineEnv{})
	if plan.Ready.Probes[0].Type != "log" {
		t.Fatalf("default: %+v", plan.Ready)
	}
	d, o, err := r.ReadyConfig(ctx, "emu", "a")
	if err != nil || d.Probes[0].Type != "log" || o == nil || o.Probes[0].Type != "image" {
		t.Fatalf("ReadyConfig: %+v %+v %v", d, o, err)
	}
	if _, _, err := r.ReadyConfig(ctx, "emu", "zzz"); err == nil {
		t.Error("unknown game")
	}
	if _, _, err := r.ReadyConfig(ctx, "nope", "a"); err == nil {
		t.Error("unknown provider")
	}
}
