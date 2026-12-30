package jobs

import (
	"errors"
	"testing"
)

// This is how a cancel reaches a move or a delete that copies between disks.
func TestStopOnReportsTheCancel(t *testing.T) {
	cancel := make(chan struct{})
	prog := stopOn(cancel)
	if err := prog(1, "f"); err != nil {
		t.Errorf("before the cancel: %v", err)
	}
	close(cancel)
	if err := prog(2, "f"); !errors.Is(err, ErrCancelled) {
		t.Errorf("after the cancel: %v; want ErrCancelled", err)
	}
}
