package mdns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/godbus/dbus/v5"
)

// Avahi D-Bus API (avahi-daemon/org.freedesktop.Avahi.*.xml).
const (
	avahiName      = "org.freedesktop.Avahi"
	avahiServer    = "org.freedesktop.Avahi.Server"
	avahiGroup     = "org.freedesktop.Avahi.EntryGroup"
	avahiIfUnspec  = int32(-1)
	avahiProtoAny  = int32(-1)
	groupCollision = int32(3)
	groupFailure   = int32(4)

	avahiCollisionError = "org.freedesktop.Avahi.CollisionError"
)

var errNoAvahi = errors.New("org.freedesktop.Avahi has no owner on the system bus")

// avahiPublisher keeps the service published through avahi: it renames the
// instance on a name collision and publishes again when avahi restarts.
type avahiPublisher struct {
	conn *dbus.Conn
	log  *slog.Logger
	port uint16
	txt  [][]byte

	mu    sync.Mutex
	name  string
	group dbus.BusObject // nil while avahi is gone
	done  chan struct{}
	wg    sync.WaitGroup
}

// startAvahi publishes the service through the avahi daemon on the system
// bus (DBUS_SYSTEM_BUS_ADDRESS, or the default socket).
func startAvahi(ctx context.Context, name string, port int, txt []string, log *slog.Logger) (*avahiPublisher, error) {
	conn, err := connectSystemBus(ctx)
	if err != nil {
		return nil, fmt.Errorf("system bus: %w", err)
	}
	var has bool
	if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, avahiName).Store(&has); err != nil {
		conn.Close()
		return nil, fmt.Errorf("system bus: %w", err)
	}
	if !has {
		conn.Close()
		return nil, errNoAvahi
	}
	p := &avahiPublisher{conn: conn, log: log, port: uint16(port), name: name, txt: avahiTXT(txt), done: make(chan struct{})}

	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	if err := conn.AddMatchSignalContext(ctx, dbus.WithMatchSender(avahiName), dbus.WithMatchInterface(avahiGroup),
		dbus.WithMatchMember("StateChanged")); err != nil {
		conn.Close()
		return nil, fmt.Errorf("avahi: %w", err)
	}
	if err := conn.AddMatchSignalContext(ctx, dbus.WithMatchSender("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, avahiName)); err != nil {
		conn.Close()
		return nil, fmt.Errorf("avahi: %w", err)
	}

	p.mu.Lock()
	err = p.publishLocked(ctx)
	p.mu.Unlock()
	if err != nil {
		conn.Close()
		return nil, err
	}
	p.wg.Add(1)
	go p.watch(signals)
	return p, nil
}

// connectSystemBus connects to the system bus within ctx. The connection
// itself outlives ctx (dbus.WithContext would close it when ctx ends, and
// avahi drops the entry groups of a client that disconnects).
func connectSystemBus(ctx context.Context) (*dbus.Conn, error) {
	type result struct {
		conn *dbus.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := dbus.ConnectSystemBus()
		ch <- result{c, err}
	}()
	select {
	case r := <-ch:
		return r.conn, r.err
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.conn != nil {
				r.conn.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// avahiTXT turns "k=v" strings into avahi's aay TXT records.
func avahiTXT(txt []string) [][]byte {
	out := make([][]byte, 0, len(txt))
	for _, t := range txt {
		out = append(out, []byte(t))
	}
	return out
}

// publishLocked creates an entry group with the service and commits it.
func (p *avahiPublisher) publishLocked(ctx context.Context) error {
	var path dbus.ObjectPath
	if err := p.conn.Object(avahiName, "/").CallWithContext(ctx, avahiServer+".EntryGroupNew", 0).Store(&path); err != nil {
		return fmt.Errorf("avahi EntryGroupNew: %w", err)
	}
	g := p.conn.Object(avahiName, path)
	// Empty domain and host: avahi's default domain (local) and its own host
	// name, which resolves to this host's addresses (Sunlight shares the host
	// network).
	for attempt := 0; ; attempt++ {
		err := g.CallWithContext(ctx, avahiGroup+".AddService", 0, avahiIfUnspec, avahiProtoAny, uint32(0),
			p.name, ServiceType, "", "", p.port, p.txt).Err
		if err == nil {
			break
		}
		// The name is already published on this host (another Sunlight?):
		// take avahi's alternative name ("Name #2") and try again.
		var derr dbus.Error
		if errors.As(err, &derr) && derr.Name == avahiCollisionError && attempt < 10 {
			alt := p.alternativeName(ctx)
			p.log.Warn("mdns: service name already published on this host, renaming", "name", p.name, "new_name", alt)
			p.name = alt
			continue
		}
		_ = g.CallWithContext(ctx, avahiGroup+".Free", 0).Err
		return fmt.Errorf("avahi AddService: %w", err)
	}
	if err := g.CallWithContext(ctx, avahiGroup+".Commit", 0).Err; err != nil {
		_ = g.CallWithContext(ctx, avahiGroup+".Free", 0).Err
		return fmt.Errorf("avahi Commit: %w", err)
	}
	p.group = g
	return nil
}

func (p *avahiPublisher) watch(signals <-chan *dbus.Signal) {
	defer p.wg.Done()
	for {
		select {
		case <-p.done:
			return
		case sig, ok := <-signals:
			if !ok {
				return
			}
			p.onSignal(sig)
		}
	}
}

func (p *avahiPublisher) onSignal(sig *dbus.Signal) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch sig.Name {
	case avahiGroup + ".StateChanged":
		if p.group == nil || sig.Path != p.group.Path() || len(sig.Body) == 0 {
			return
		}
		state, _ := sig.Body[0].(int32)
		switch state {
		case groupCollision:
			alt := p.alternativeName(context.Background())
			p.log.Warn("mdns: service name already taken on the network, renaming", "name", p.name, "new_name", alt)
			_ = p.group.Call(avahiGroup+".Free", 0).Err
			p.group = nil
			p.name = alt
			if err := p.publishLocked(context.Background()); err != nil {
				p.log.Warn("mdns: avahi publish failed", "err", err.Error())
			}
		case groupFailure:
			p.log.Warn("mdns: avahi could not publish the service", "name", p.name)
		}
	case "org.freedesktop.DBus.NameOwnerChanged":
		if len(sig.Body) < 3 {
			return
		}
		if owner, _ := sig.Body[2].(string); owner == "" {
			p.log.Warn("mdns: avahi left the system bus; Sunlight is not advertised until it comes back")
			p.group = nil
			return
		}
		// A (re)started avahi has forgotten our entry group.
		p.group = nil
		if err := p.publishLocked(context.Background()); err != nil {
			p.log.Warn("mdns: avahi publish failed", "err", err.Error())
		} else {
			p.log.Info("mdns: published again through the restarted avahi", "name", p.name)
		}
	}
}

// alternativeName asks avahi for the next name after p.name ("Name #2").
func (p *avahiPublisher) alternativeName(ctx context.Context) string {
	var alt string
	if err := p.conn.Object(avahiName, "/").CallWithContext(ctx, avahiServer+".GetAlternativeServiceName", 0, p.name).Store(&alt); err != nil || alt == "" || alt == p.name {
		return p.name + " (2)"
	}
	return alt
}

func (p *avahiPublisher) currentName() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.name
}

// stop withdraws the service and closes the bus connection.
func (p *avahiPublisher) stop() error {
	select {
	case <-p.done:
		return nil
	default:
	}
	close(p.done)
	p.mu.Lock()
	if p.group != nil {
		_ = p.group.Call(avahiGroup+".Free", 0).Err
		p.group = nil
	}
	p.mu.Unlock()
	err := p.conn.Close()
	p.wg.Wait()
	return err
}
