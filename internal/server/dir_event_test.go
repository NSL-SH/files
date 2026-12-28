package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yundera/files/internal/live"
)

// The browser compares the event's path with the open folder exactly, so a change
// to a top-level item must announce "/", not "/.".
func TestRootChangesAreAnnouncedAsSlash(t *testing.T) {
	h, root := newFSServer(t)
	for _, name := range []string{"rename.txt", "move.txt", "delete.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, srv.URL+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	// next returns the data of the next message on a channel.
	next := func(channel string) json.RawMessage {
		t.Helper()
		for {
			_, b, err := conn.Read(ctx)
			if err != nil {
				t.Fatalf("waiting for a %q message: %v", channel, err)
			}
			var env live.Envelope
			if err := json.Unmarshal(b, &env); err != nil {
				t.Fatal(err)
			}
			if env.Channel == channel {
				return env.Data
			}
		}
	}

	// Subscriptions are handled in order and only trash answers with a snapshot,
	// so that snapshot means the dir subscription is in place.
	for _, ch := range []string{live.ChannelDir, live.ChannelTrash} {
		msg := `{"type":"subscribe","channel":"` + ch + `"}`
		if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}
	next(live.ChannelTrash)

	for _, c := range []struct {
		route, body string
		status      int
		events      int
	}{
		{"/api/fs/rename", `{"path":"/rename.txt","newName":"renamed.txt"}`, http.StatusOK, 1},
		{"/api/fs/delete", `{"paths":["/delete.txt"]}`, http.StatusAccepted, 1},
		// A move announces the source folder first, then the destination.
		{"/api/fs/move", `{"sources":["/move.txt"],"dest":"/Documents"}`, http.StatusAccepted, 2},
	} {
		if rec := post(t, h, c.route, c.body); rec.Code != c.status {
			t.Fatalf("%s = %d %s; want %d", c.route, rec.Code, rec.Body.String(), c.status)
		}
		for i := 0; i < c.events; i++ {
			var got struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(next(live.ChannelDir), &got); err != nil {
				t.Fatal(err)
			}
			if i == 0 && got.Path != "/" {
				t.Errorf("%s announced %q; want \"/\"", c.route, got.Path)
			}
		}
	}
}
