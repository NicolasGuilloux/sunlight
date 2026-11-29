package provider

import "github.com/NicolasGuilloux/sunlight/internal/prompt"

// PromptUser is implemented by providers that ask the user questions during
// an operation (for example which library to install a game into). The
// registry gives them its prompter when they are added, or when SetPrompter
// is called.
type PromptUser interface {
	SetPrompter(prompt.Prompter)
}

// SetPrompter sets the prompter given to providers, now and when they are
// added later.
func (r *Registry) SetPrompter(p prompt.Prompter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prompter = p
	for _, pr := range r.providers {
		r.givePrompterLocked(pr)
	}
}

func (r *Registry) givePrompterLocked(p Provider) {
	if pu, ok := p.(PromptUser); ok && r.prompter != nil {
		pu.SetPrompter(r.prompter)
	}
}
