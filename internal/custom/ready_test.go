package custom

import (
	"context"
	"testing"

	"github.com/NicolasGuilloux/sunlight/internal/provider"
)

func TestReadyFromDefinitionAndEntry(t *testing.T) {
	logProbe := provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "log", Path: "~/emu.log", Pattern: "Boot done"}}}
	imgProbe := provider.ReadyConfig{TimeoutSeconds: 300, Probes: []provider.ReadyProbe{{Type: "image", Image: "zelda.png"}}}
	def := Definition{ID: "emu", Name: "Emu", Command: "/bin/emu {name}", Ready: &logProbe,
		Games: []Entry{{Name: "Zelda", Ready: &imgProbe}, {Name: "Mario"}}}
	if err := def.Validate(nil); err != nil {
		t.Fatal(err)
	}
	p := New(def, Env{Log: quiet}, Hooks{})
	ctx := context.Background()
	plan, err := p.LaunchPlan(ctx, "zelda", provider.SunshineEnv{})
	if err != nil || plan.Ready.TimeoutSeconds != 300 || plan.Ready.Probes[0].Type != "image" {
		t.Fatalf("zelda: %+v %v", plan.Ready, err)
	}
	plan, _ = p.LaunchPlan(ctx, "mario", provider.SunshineEnv{})
	if len(plan.Ready.Probes) != 1 || plan.Ready.Probes[0].Type != "log" {
		t.Fatalf("mario: %+v", plan.Ready)
	}
	if c, err := p.ReadyDefault(ctx, "zelda"); err != nil || c.TimeoutSeconds != 300 {
		t.Errorf("ReadyDefault: %+v %v", c, err)
	}

	bad := def
	bad.Ready = &provider.ReadyConfig{Probes: []provider.ReadyProbe{{Type: "log"}}}
	if err := bad.Validate(nil); err == nil {
		t.Error("invalid provider ready accepted")
	}
	bad = def
	bad.Games = []Entry{{Name: "X", Ready: &provider.ReadyConfig{Match: "most"}}}
	if err := bad.Validate(nil); err == nil {
		t.Error("invalid entry ready accepted")
	}
}
