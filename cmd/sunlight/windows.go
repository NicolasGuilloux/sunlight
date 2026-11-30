package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/NicolasGuilloux/sunlight/internal/display"
)

// runWindows prints the window stack the ready probes see, once or every
// change during -watch: one JSON line per snapshot, with the time. A debug
// aid for game.ready (which window, mapped or not, its size, the stacking,
// the focus).
func runWindows(args []string) error {
	var watch, every time.Duration
	f := newFlags("windows")
	f.DurationVar(&watch, "watch", 0, "keep printing changes for this long (0: print once)")
	f.DurationVar(&every, "interval", 100*time.Millisecond, "check period with -watch")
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
	enc := json.NewEncoder(os.Stdout)
	last := ""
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
		if watch <= 0 || time.Now().After(end) {
			return nil
		}
		time.Sleep(every)
	}
}
