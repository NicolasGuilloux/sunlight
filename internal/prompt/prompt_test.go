package prompt

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/events"
)

func choice() Prompt {
	return Prompt{Provider: "steam", GameID: "620", GameName: "Portal 2", Title: "Where to install Portal 2?",
		Options: []Option{
			{ID: "/a", Label: "/a", Detail: "412 GB free", Recommended: true},
			{ID: "/b", Label: "/b", Disabled: true, DisabledReason: "Not enough space"},
		}}
}

func next(t *testing.T, ch <-chan events.Event) events.Event {
	t.Helper()
	select {
	case e := <-ch:
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
		return events.Event{}
	}
}

func TestLifecycle(t *testing.T) {
	b := events.NewBroker()
	ch, stop := b.Subscribe(8)
	defer stop()
	m := NewManager(b, "en", nil)

	tk, err := m.Open(choice())
	if err != nil {
		t.Fatal(err)
	}
	e := next(t, ch)
	created, ok := e.Data.(Created)
	if e.Type != events.PromptCreated || !ok || created.Prompt.ID != tk.ID() {
		t.Fatalf("created event %+v", e)
	}
	p := created.Prompt
	if p.State != StateOpen || p.Kind != KindChoice || p.ExpiresAt.Sub(p.CreatedAt) != DefaultTTL || p.Answer != "" {
		t.Errorf("open prompt %+v", p)
	}
	if l := m.List(); len(l) != 1 || l[0].ID != tk.ID() {
		t.Errorf("list %+v", l)
	}

	got, err := m.Answer(tk.ID(), "/a", "iPhone")
	if err != nil || got.State != StateAnswered || got.Answer != "/a" {
		t.Fatalf("answer: %+v %v", got, err)
	}
	e = next(t, ch)
	if closed, ok := e.Data.(Closed); e.Type != events.PromptClosed || !ok || closed != (Closed{ID: tk.ID(), State: StateAnswered, Answer: "/a"}) {
		t.Errorf("closed event %+v", e)
	}
	if ans, err := tk.Wait(context.Background()); ans != "/a" || err != nil {
		t.Errorf("wait: %q %v", ans, err)
	}
	if l := m.List(); len(l) != 0 {
		t.Errorf("closed prompt still listed: %+v", l)
	}
	if p, err := m.Get(tk.ID()); err != nil || p.State != StateAnswered {
		t.Errorf("get closed: %+v %v", p, err)
	}
	if _, err := m.Get("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get unknown: %v", err)
	}
}

func TestFirstAnswerWins(t *testing.T) {
	m := NewManager(nil, "en", nil)
	p := choice()
	p.Options[1].Disabled = false
	tk, _ := m.Open(p)
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins, closed := 0, 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			opt := "/a"
			if i%2 == 1 {
				opt = "/b"
			}
			_, err := m.Answer(tk.ID(), opt, "device")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				wins++
			case errors.Is(err, ErrClosed):
				closed++
			default:
				t.Errorf("answer: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if wins != 1 || closed != 19 {
		t.Errorf("wins %d, closed %d", wins, closed)
	}
	// A late answer gets the closed prompt with the winning answer.
	got, err := m.Answer(tk.ID(), "/a", "late")
	if !errors.Is(err, ErrClosed) || got.State != StateAnswered || got.Answer == "" {
		t.Errorf("late answer: %+v %v", got, err)
	}
	if _, err := m.Cancel(tk.ID(), "late"); !errors.Is(err, ErrClosed) {
		t.Errorf("cancel after answer: %v", err)
	}
}

func TestInvalidOption(t *testing.T) {
	m := NewManager(nil, "en", nil)
	tk, _ := m.Open(choice())
	for _, opt := range []string{"/b", "/nope", ""} {
		if _, err := m.Answer(tk.ID(), opt, "x"); !errors.Is(err, ErrInvalidOption) {
			t.Errorf("answer %q: %v", opt, err)
		}
	}
	if p, _ := m.Get(tk.ID()); p.State != StateOpen {
		t.Errorf("invalid answers closed the prompt: %+v", p)
	}
	if _, err := m.Answer("nope", "/a", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown prompt: %v", err)
	}
}

func TestCancelAbortsWaiter(t *testing.T) {
	m := NewManager(nil, "en", nil)
	tk, _ := m.Open(choice())
	res := make(chan error, 1)
	go func() {
		_, err := tk.Wait(context.Background())
		res <- err
	}()
	if p, err := m.Cancel(tk.ID(), "iPad"); err != nil || p.State != StateCancelled {
		t.Fatalf("cancel: %+v %v", p, err)
	}
	if err := <-res; !errors.Is(err, ErrCancelled) {
		t.Errorf("waiter got %v", err)
	}
}

func TestExpiryAbortsWaiter(t *testing.T) {
	b := events.NewBroker()
	ch, stop := b.Subscribe(8)
	defer stop()
	m := NewManager(b, "en", nil)
	m.TTL = 30 * time.Millisecond
	_, err := m.Ask(context.Background(), choice())
	if !errors.Is(err, ErrExpired) {
		t.Fatalf("ask: %v", err)
	}
	next(t, ch) // created
	e := next(t, ch)
	if c, ok := e.Data.(Closed); e.Type != events.PromptClosed || !ok || c.State != StateExpired || c.Answer != "" {
		t.Errorf("expiry event %+v", e)
	}
	if l := m.List(); len(l) != 0 {
		t.Errorf("expired prompt listed")
	}
}

func TestAskContextCancelled(t *testing.T) {
	m := NewManager(nil, "en", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := m.Ask(ctx, choice()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ask: %v", err)
	}
	for _, p := range m.prompts {
		if p.p.State != StateCancelled {
			t.Errorf("prompt left %s", p.p.State)
		}
	}
}

func TestConfirmOptions(t *testing.T) {
	m := NewManager(nil, "fr", nil)
	tk, err := m.Open(Prompt{Provider: "custom", Kind: KindConfirm, Title: "Écraser la sauvegarde ?"})
	if err != nil {
		t.Fatal(err)
	}
	p := tk.Prompt()
	if len(p.Options) != 2 || p.Options[0].ID != OptionOK || p.Options[1].ID != OptionCancel || p.Options[1].Label != "Annuler" {
		t.Errorf("confirm options %+v", p.Options)
	}
	// The cancel option is an answer, not a cancel of the prompt.
	if err := tk.Answer(OptionCancel, "x"); err != nil {
		t.Fatal(err)
	}
	if ans, err := tk.Wait(context.Background()); ans != OptionCancel || err != nil {
		t.Errorf("wait %q %v", ans, err)
	}
	if _, err := m.Open(Prompt{Provider: "x", Kind: KindConfirm, Title: "t", Options: []Option{{ID: "yes", Label: "Yes"}}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("confirm with custom options: %v", err)
	}
}

func TestValidation(t *testing.T) {
	m := NewManager(nil, "en", nil)
	for name, p := range map[string]Prompt{
		"no provider": {Title: "t", Options: []Option{{ID: "a", Label: "A"}}},
		"no title":    {Provider: "p", Options: []Option{{ID: "a", Label: "A"}}},
		"no options":  {Provider: "p", Title: "t"},
		"bad kind":    {Provider: "p", Title: "t", Kind: "free_text", Options: []Option{{ID: "a", Label: "A"}}},
		"duplicate":   {Provider: "p", Title: "t", Options: []Option{{ID: "a", Label: "A"}, {ID: "a", Label: "B"}}},
		"no label":    {Provider: "p", Title: "t", Options: []Option{{ID: "a"}}},
	} {
		if _, err := m.Open(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTicketCancelIsIdempotent(t *testing.T) {
	m := NewManager(nil, "en", nil)
	tk, _ := m.Open(choice())
	tk.Cancel("operation")
	tk.Cancel("operation")
	if p := tk.Prompt(); p.State != StateCancelled {
		t.Errorf("state %s", p.State)
	}
	select {
	case <-tk.Done():
	default:
		t.Error("done not closed")
	}
}

func TestPurgeKeepsRecentlyClosed(t *testing.T) {
	m := NewManager(nil, "en", nil)
	m.Keep = time.Millisecond
	tk, _ := m.Open(choice())
	tk.Cancel("x")
	time.Sleep(5 * time.Millisecond)
	m.Open(choice()) // purges
	if _, err := m.Get(tk.ID()); !errors.Is(err, ErrNotFound) {
		t.Errorf("old closed prompt kept: %v", err)
	}
}
