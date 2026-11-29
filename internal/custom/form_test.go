package custom

import (
	"reflect"
	"strings"
	"testing"
)

func jsonKeys(t reflect.Type) map[string]bool {
	keys := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}

// Every field of the forms must edit a real key, or the UI would save
// values the server rejects (definitions are decoded strictly).
func TestFormKeysExist(t *testing.T) {
	defKeys := jsonKeys(reflect.TypeOf(Definition{}))
	scanKeys := jsonKeys(reflect.TypeOf(ScanRoot{}))
	for name, f := range map[string]Form{"base": BaseForm([]Type{{Name: "x"}}), "manual": ManualForm()} {
		for _, s := range f.Sections {
			for _, fld := range s.Fields {
				if !defKeys[fld.Key] {
					t.Errorf("%s form, section %s: %q is not a definition key", name, s.ID, fld.Key)
				}
			}
			for _, fld := range s.Item {
				if !scanKeys[fld.Key] {
					t.Errorf("%s form, section %s: %q is not a scan folder key", name, s.ID, fld.Key)
				}
			}
			if s.Kind == SectionScan && len(s.Item) == 0 {
				t.Errorf("%s form: scan section without item fields", name)
			}
		}
	}
}

func TestManagerForm(t *testing.T) {
	m := &Manager{Types: map[string]Type{
		"emu": {Name: "emu", Label: "Emu", Form: func(f *Form) {
			f.Section("scan").Help = "emu folders"
			f.Remove("labels")
		}},
	}}
	if got := m.Form(Definition{ID: ManualID}); got.Section("scan") != nil || got.Section("games") == nil {
		t.Errorf("manual form: want games and no scan section, got %+v", got)
	}
	f := m.Form(Definition{ID: "x", Type: "emu"})
	if f.Section("scan").Help != "emu folders" || f.Section("labels") != nil {
		t.Errorf("type hook not applied: %+v", f)
	}
	if plain := m.Form(Definition{ID: "x"}); plain.Section("scan").Help == "emu folders" || plain.Section("labels") == nil {
		t.Error("type hook leaked into the plain form")
	}
	opts := f.Section("general").Field("type").Options
	if len(opts) != 2 || opts[1].Value != "emu" || opts[1].Label != "Emu" {
		t.Errorf("type options: %+v", opts)
	}
	forms := m.Forms()
	if _, ok := forms[""]; !ok || len(forms) != 2 {
		t.Errorf("Forms: %v", forms)
	}
}
