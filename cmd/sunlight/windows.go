package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/display"
)

// runWindows prints the window stack the ready probes see, once or every
// change during -watch: one JSON line per snapshot, with the time. A debug
// aid for game.ready (which window, mapped or not, its size, the stacking,
// the focus). On KDE Wayland, KWin's own stack is printed too ("kwin"
// lines, one per change KWin reports): what the compositor really shows.
func runWindows(args []string) error {
	var watch, every time.Duration
	var noKWin bool
	f := newFlags("windows")
	f.DurationVar(&watch, "watch", 0, "keep printing changes for this long (0: print once)")
	f.DurationVar(&every, "interval", 100*time.Millisecond, "check period with -watch")
	f.BoolVar(&noKWin, "no-kwin", false, "do not follow KWin's own window stack")
	if err := f.Parse(args); err != nil {
		return err
	}
	d, err := display.Open()
	if err != nil {
		return err
	}
	defer d.Close()
	in, ok := d.(display.Inspector)
	if !ok {
		return errors.New("this display cannot list its windows")
	}
	kin, _ := d.(display.KWinInspector)
	if noKWin {
		kin = nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	enc := json.NewEncoder(os.Stdout)
	last, lastK := "", ""
	end := time.Now().Add(watch)
	for {
		s, err := in.Snapshot()
		if err != nil {
			fmt.Fprintln(os.Stderr, "snapshot:", err)
		} else if b, _ := json.Marshal(s); string(b) != last {
			last = string(b)
			enc.Encode(struct {
				Time string `json:"time"`
				display.Snapshot
			}{time.Now().Format("15:04:05.000"), s})
		}
		if kin != nil {
			snaps, err := kin.KWin()
			if err != nil {
				fmt.Fprintln(os.Stderr, "kwin:", err)
				kin = nil
			}
			for _, k := range snaps {
				t := k.Time
				k.Time = time.Time{}
				if b, _ := json.Marshal(k); string(b) != lastK {
					lastK = string(b)
					enc.Encode(struct {
						Time string               `json:"time"`
						KWin display.KWinSnapshot `json:"kwin"`
					}{t.Format("15:04:05.000"), k})
				}
			}
		}
		if watch <= 0 || time.Now().After(end) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil // closes the display: KWin unloads the script
		case <-time.After(every):
		}
	}
}
