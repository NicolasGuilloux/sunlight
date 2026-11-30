package display

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

// kwinWatch follows KWin's window stack through a KWin script: the script
// sends a snapshot (JSON) over the session bus each time a window appears,
// goes away, changes focus, size, opacity or full screen state, or gets its
// first frame. KWin has no D-Bus call that lists windows, and polling
// would miss what happens between two looks.
type kwinWatch struct {
	conn   *dbus.Conn
	kwin   string // unique bus name of KWin, the only accepted sender
	plugin string
	file   string

	mu      sync.Mutex
	cur     *KWinSnapshot
	pending []KWinSnapshot // received since the last take
	first   chan struct{}
}

const (
	kwinPath  = "/io/github/sunlight/KWin"
	kwinIface = "io.github.sunlight.KWin"
	// kwinPendingMax bounds the snapshots kept between two looks.
	kwinPendingMax = 512
)

// kwinScript reports the stack to %[1]s (the watcher's unique bus name).
// Signals a KWin version lacks are skipped.
const kwinScript = `(function () {
var DEST = %[1]q, PATH = %[2]q, IFACE = %[3]q;
// KWin 6 does not expose readyForPainting to scripts, only its change
// signal: a window is painted once that fires or a first frame damages it.
// Windows already there when the script starts count as painted.
var painted = {};
function kind(w) {
  if (w.desktopWindow) return "desktop";
  if (w.dock) return "dock";
  if (w.notification || w.criticalNotification) return "notification";
  if (w.onScreenDisplay) return "osd";
  if (w.dialog) return "dialog";
  if (w.normalWindow) return "normal";
  return "other";
}
function info(w) {
  var g = w.frameGeometry, id = String(w.internalId);
  return {id: id, pid: w.pid || 0,
    title: String(w.caption || ""), class: String(w.resourceClass || ""), kind: kind(w),
    fullscreen: !!w.fullScreen, active: !!w.active, ready: !!painted[id],
    hidden: !!w.hidden, minimized: !!w.minimized, opacity: Number(w.opacity),
    x: Math.round(g.x), y: Math.round(g.y), w: Math.round(g.width), h: Math.round(g.height)};
}
// A watcher killed before it could unload the script leaves it loaded:
// stop reporting once its bus name is gone.
var dead = false, checked = 0;
function alive() {
  var now = Date.now();
  if (now - checked < 5000) return;
  checked = now;
  callDBus("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "NameHasOwner", DEST,
    function (has) { if (!has) dead = true; });
}
function report() {
  if (dead) return;
  alive();
  var l = workspace.stackingOrder, out = [];
  for (var i = 0; i < l.length; i++) {
    if (l[i].deleted) continue;
    try { out.push(info(l[i])); } catch (e) {}
  }
  var a = workspace.activeWindow, s = workspace.virtualScreenGeometry;
  callDBus(DEST, PATH, IFACE, "Update", JSON.stringify({windows: out, active: a ? String(a.internalId) : "",
    screen_x: Math.round(s.x), screen_y: Math.round(s.y), screen_w: Math.round(s.width), screen_h: Math.round(s.height)}));
}
function on(obj, sig, f) { try { obj[sig].connect(f || report); } catch (e) {} }
function follow(w) {
  var id = String(w.internalId);
  var paint = function () { if (!painted[id]) { painted[id] = true; report(); } };
  on(w, "readyForPaintingChanged", paint);
  on(w, "damaged", paint);
  ["fullScreenChanged", "activeChanged", "hiddenChanged", "minimizedChanged", "opacityChanged",
   "frameGeometryChanged", "stackingOrderChanged"].forEach(function (s) { on(w, s); });
}
var l = workspace.stackingOrder;
for (var i = 0; i < l.length; i++) { painted[String(l[i].internalId)] = true; follow(l[i]); }
on(workspace, "windowAdded", function (w) { follow(w); report(); });
on(workspace, "windowRemoved", function (w) { delete painted[String(w.internalId)]; report(); });
["windowActivated", "virtualScreenGeometryChanged"].forEach(function (s) { on(workspace, s); });
report();
})();
`

// sessionBusAddress is DBUS_SESSION_BUS_ADDRESS, or the user's bus socket
// (the runner, started by Sunshine, may lack the variable).
func sessionBusAddress() string {
	if a := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); a != "" {
		return a
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = "/run/user/" + strconv.Itoa(os.Getuid())
	}
	return "unix:path=" + dir + "/bus"
}

// errNoKWin: KWin is not running on the session bus (another desktop, or
// Xorg): the X11 stack is all there is.
var errNoKWin = errors.New("KWin is not on the session bus")

// openKWin loads the script into KWin and waits up to wait for its first
// snapshot.
func openKWin(wait time.Duration) (*kwinWatch, error) {
	conn, err := dbus.Connect(sessionBusAddress())
	if err != nil {
		return nil, fmt.Errorf("session bus: %w", err)
	}
	k := &kwinWatch{conn: conn, first: make(chan struct{})}
	fail := func(err error) (*kwinWatch, error) { k.close(); return nil, err }
	if err := conn.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, "org.kde.KWin").Store(&k.kwin); err != nil {
		return fail(errNoKWin)
	}
	if err := conn.Export(kwinReceiver{k}, kwinPath, kwinIface); err != nil {
		return fail(err)
	}
	f, err := os.CreateTemp("", "sunlight-kwin-*.js")
	if err != nil {
		return fail(err)
	}
	k.file = f.Name()
	_, err = fmt.Fprintf(f, kwinScript, conn.Names()[0], kwinPath, kwinIface)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fail(err)
	}
	k.plugin = "sunlight-ready-" + strconv.Itoa(os.Getpid())
	scripting := conn.Object("org.kde.KWin", "/Scripting")
	scripting.Call("org.kde.kwin.Scripting.unloadScript", 0, k.plugin) // a leftover of a reused pid
	var id int32
	if err := scripting.Call("org.kde.kwin.Scripting.loadScript", 0, k.file, k.plugin).Store(&id); err != nil {
		k.plugin = ""
		return fail(fmt.Errorf("KWin loadScript: %w", err))
	}
	if id < 0 {
		k.plugin = ""
		return fail(errors.New("KWin refused the script"))
	}
	script := conn.Object("org.kde.KWin", dbus.ObjectPath("/Scripting/Script"+strconv.Itoa(int(id))))
	if err := script.Call("org.kde.kwin.Script.run", 0).Err; err != nil {
		return fail(fmt.Errorf("KWin script run: %w", err))
	}
	select {
	case <-k.first:
		return k, nil
	case <-time.After(wait):
		return fail(errors.New("no window list from the KWin script"))
	}
}

// kwinReceiver is the D-Bus object the script calls.
type kwinReceiver struct{ k *kwinWatch }

// Update receives one snapshot.
func (r kwinReceiver) Update(sender dbus.Sender, data string) *dbus.Error {
	k := r.k
	if string(sender) != k.kwin {
		return dbus.MakeFailedError(errors.New("not KWin"))
	}
	var s KWinSnapshot
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		return dbus.MakeFailedError(err)
	}
	s.Time = time.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cur == nil {
		close(k.first)
	}
	k.cur = &s
	if len(k.pending) >= kwinPendingMax {
		k.pending = k.pending[1:]
	}
	k.pending = append(k.pending, s)
	return nil
}

// take returns the snapshots received since the last take, ending with the
// current one (repeated when nothing changed).
func (k *kwinWatch) take() []KWinSnapshot {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := k.pending
	k.pending = nil
	if k.cur != nil && len(out) == 0 {
		out = []KWinSnapshot{*k.cur}
	}
	return out
}

func (k *kwinWatch) current() (KWinSnapshot, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cur == nil {
		return KWinSnapshot{}, false
	}
	return *k.cur, true
}

// healthy: KWin is still the one that loaded the script (a restarted KWin
// lost it, and the last snapshot would never change again).
func (k *kwinWatch) healthy() bool {
	var owner string
	err := k.conn.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, "org.kde.KWin").Store(&owner)
	return err == nil && owner == k.kwin
}

func (k *kwinWatch) close() {
	if k.plugin != "" {
		k.conn.Object("org.kde.KWin", "/Scripting").Call("org.kde.kwin.Scripting.unloadScript", 0, k.plugin)
	}
	if k.file != "" {
		os.Remove(k.file)
	}
	k.conn.Close()
}
