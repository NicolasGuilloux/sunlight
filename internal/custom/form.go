package custom

// A Form tells the web UI how to edit a definition: sections of typed
// fields bound to the keys of the definition JSON. The UI renders any form,
// so a type (or the manual provider) shapes its settings page by changing
// the form, without UI code of its own.
type Form struct {
	Sections []FormSection `json:"sections"`
}

// Section kinds.
const (
	SectionFields = "fields" // Fields edit keys of the definition
	SectionScan   = "scan"   // the "scan" list; Item edits one folder
	SectionGames  = "games"  // the games listed by hand, edited one by one
)

// FormSection is a group of settings.
type FormSection struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Help  string `json:"help,omitempty"`
	// Fields of a "fields" section.
	Fields []Field `json:"fields,omitempty"`
	// Item fields of a "scan" section, bound to the keys of a folder.
	Item []Field `json:"item,omitempty"`
	// Collapsed sections start closed (rarely changed settings).
	Collapsed bool `json:"collapsed,omitempty"`
}

// Field kinds.
const (
	FieldText     = "text"     // one line
	FieldTextarea = "textarea" // several lines
	FieldPath     = "path"     // a file or folder on the PC (monospace)
	FieldCommand  = "command"  // a command template (monospace, placeholders)
	FieldBool     = "bool"     // a checkbox; Default is its value when unset
	FieldList     = "list"     // comma-separated values, saved as a JSON array
	FieldSelect   = "select"   // one of Options
	FieldEnv      = "env"      // KEY=value lines, saved as a JSON object
)

// Field is one setting.
type Field struct {
	Key         string   `json:"key"`
	Kind        string   `json:"kind"`
	Label       string   `json:"label"`
	Help        string   `json:"help,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Options     []Option `json:"options,omitempty"`
	// Default is the value of a bool when the key is absent.
	Default bool `json:"default,omitempty"`
	// Wide fields take the whole row.
	Wide bool `json:"wide,omitempty"`
	// ReadOnlySaved fields cannot change once the definition is saved (the id).
	ReadOnlySaved bool `json:"read_only_saved,omitempty"`
}

// Option is a choice of a select field.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Field returns the field with key in the section, or nil.
func (s *FormSection) Field(key string) *Field {
	for i := range s.Fields {
		if s.Fields[i].Key == key {
			return &s.Fields[i]
		}
	}
	for i := range s.Item {
		if s.Item[i].Key == key {
			return &s.Item[i]
		}
	}
	return nil
}

// Section returns the section with id, or nil.
func (f *Form) Section(id string) *FormSection {
	for i := range f.Sections {
		if f.Sections[i].ID == id {
			return &f.Sections[i]
		}
	}
	return nil
}

// Remove drops sections by id.
func (f *Form) Remove(ids ...string) {
	out := f.Sections[:0]
	for _, s := range f.Sections {
		keep := true
		for _, id := range ids {
			if s.ID == id {
				keep = false
			}
		}
		if keep {
			out = append(out, s)
		}
	}
	f.Sections = out
}

const placeholderHelp = "Placeholders: {exe} {path} {file} {stem} {dir} {name} {id} {platform}, and from the stream {width} {height} {fps} {hdr} {resolution}."

// BaseForm is the form of a plain definition: an emulator or launcher whose
// games come from folders and/or a list made by hand.
func BaseForm(types []Type) Form {
	typeOptions := []Option{{Value: "", Label: "None: set everything by hand"}}
	for _, t := range types {
		typeOptions = append(typeOptions, Option{Value: t.Name, Label: t.Title()})
	}
	return Form{Sections: []FormSection{
		{
			ID: "general", Kind: SectionFields, Title: "General",
			Fields: []Field{
				{Key: "name", Kind: FieldText, Label: "Name", Required: true, Placeholder: "My emulator", Help: "Shown in the library and in Moonshine."},
				{Key: "id", Kind: FieldText, Label: "Id", Required: true, Placeholder: "my-emulator", ReadOnlySaved: true,
					Help: "Lowercase letters, digits and dashes; it names the file in the data directory and cannot change later."},
				{Key: "type", Kind: FieldSelect, Label: "Program", Options: typeOptions,
					Help: "A known program fills the empty settings with its defaults (shown in grey)."},
				{Key: "description", Kind: FieldText, Label: "Description", Wide: true},
				{Key: "disabled", Kind: FieldBool, Label: "Disabled: keep the settings but hide its games"},
			},
		},
		{
			ID: "launch", Kind: SectionFields, Title: "Launching",
			Help: "How a game starts. Sunlight stops a game by stopping this process and its children.",
			Fields: []Field{
				{Key: "executable", Kind: FieldPath, Label: "Program", Placeholder: "/usr/bin/my-emulator", Wide: true,
					Help: "The emulator or launcher, used as {exe} in the command."},
				{Key: "command", Kind: FieldCommand, Label: "Command", Placeholder: "{exe} --fullscreen {path}", Wide: true, Help: placeholderHelp},
				{Key: "shell", Kind: FieldBool, Label: "Run through a shell (pipes, variables, &&)"},
				{Key: "working_dir", Kind: FieldPath, Label: "Working directory"},
				{Key: "env", Kind: FieldEnv, Label: "Environment", Placeholder: "SDL_VIDEODRIVER=wayland", Help: "One KEY=value per line."},
			},
		},
		{
			ID: "scan", Kind: SectionScan, Title: "Game folders",
			Help: "Folders searched for game files. Every matching file becomes a game.",
			Item: []Field{
				{Key: "path", Kind: FieldPath, Label: "Folder", Required: true, Placeholder: "/mnt/roms/snes", Wide: true},
				{Key: "label", Kind: FieldText, Label: "Label", Placeholder: "Super Nintendo", Help: "Added to the categories of its games."},
				{Key: "platform", Kind: FieldText, Label: "Platform", Placeholder: "snes", Help: "Helps find the right artwork and details."},
				{Key: "extensions", Kind: FieldList, Label: "Extensions", Placeholder: ".sfc, .smc", Help: "Comma separated, with the dot."},
				{Key: "exclude", Kind: FieldText, Label: "Exclude", Placeholder: "(?i)beta", Help: "Regular expression on file names."},
				{Key: "recursive", Kind: FieldBool, Label: "Search subfolders", Default: true},
				{Key: "clean_names", Kind: FieldBool, Label: "Clean names (drop versions, regions, tags)"},
				{Key: "skip_updates", Kind: FieldBool, Label: "Skip updates and DLC files"},
			},
		},
		{
			ID: "games", Kind: SectionGames, Title: "Games added by hand",
			Help: "Games listed one by one. An entry with the id of a scanned game overrides what the scan found.",
		},
		{
			ID: "labels", Kind: SectionFields, Title: "Labels", Collapsed: true,
			Help: "Applied to every game of this provider.",
			Fields: []Field{
				{Key: "platform", Kind: FieldText, Label: "Platform", Placeholder: "switch"},
				{Key: "categories", Kind: FieldList, Label: "Categories", Placeholder: "Nintendo, Couch"},
				{Key: "tags", Kind: FieldList, Label: "Tags"},
				{Key: "steam_shortcut_art", Kind: FieldBool, Label: "Use the artwork of matching Steam shortcuts (Steam ROM Manager)"},
			},
		},
	}}
}

// ManualForm is the form of the manual provider: a list of games, each with
// its own command.
func ManualForm() Form {
	return Form{Sections: []FormSection{
		{
			ID: "games", Kind: SectionGames, Title: "Games",
			Help: "Each game has a name and the command that starts it. Artwork and details are found automatically from the name.",
		},
		{
			ID: "general", Kind: SectionFields, Title: "Settings", Collapsed: true,
			Fields: []Field{
				{Key: "name", Kind: FieldText, Label: "Name", Placeholder: "Custom games", Help: "Shown in the library."},
				{Key: "shell", Kind: FieldBool, Label: "Run commands through a shell by default", Default: false},
				{Key: "env", Kind: FieldEnv, Label: "Environment for every game", Placeholder: "DISPLAY=:0", Help: "One KEY=value per line."},
				{Key: "categories", Kind: FieldList, Label: "Categories for every game"},
			},
		},
	}}
}

// Title is the short name of a type, for menus.
func (t Type) Title() string {
	if t.Label != "" {
		return t.Label
	}
	return t.Name
}

// Form returns the form that edits def.
func (m *Manager) Form(def Definition) Form {
	if def.ID == ManualID {
		return ManualForm()
	}
	f := BaseForm(m.TypeList())
	if t, ok := m.Types[def.Type]; ok && t.Form != nil {
		t.Form(&f)
	}
	return f
}

// Forms returns the form of a new definition for each type, "" for none.
func (m *Manager) Forms() map[string]Form {
	out := map[string]Form{"": m.Form(Definition{})}
	for name := range m.Types {
		out[name] = m.Form(Definition{Type: name})
	}
	return out
}
