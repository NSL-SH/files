package jobs

import (
	"testing"
	"time"
)

// The tray renders the snapshot as received, so the order must not depend on map
// iteration: oldest first, ties broken by id.
func TestStatesAreInAStableOrder(t *testing.T) {
	r, _ := newReg(t)
	base := time.Now().UTC()
	for id, started := range map[string]time.Time{
		"e": base,
		"d": base.Add(time.Second),
		"b": base.Add(2 * time.Second),
		"c": base.Add(2 * time.Second),
		"a": base.Add(3 * time.Second),
	} {
		r.jobs[id] = &State{ID: id, Phase: PhaseRunning, StartedAt: started}
	}
	for i := 0; i < 20; i++ {
		got := ""
		for _, st := range r.States() {
			got += st.ID
		}
		if got != "edbca" {
			t.Fatalf("States order = %q; want %q", got, "edbca")
		}
	}
}
