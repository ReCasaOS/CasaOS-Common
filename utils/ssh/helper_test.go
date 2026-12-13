package ssh

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

// The shell's output reaches the browser in text frames, which must be whole UTF-8:
// a browser fails the socket on a character cut in two (CasaOS#318).
func TestTakeKeepsACutCharacterForTheNextFrame(t *testing.T) {
	w := new(wsBufferWriter)
	box := []byte("┐09:13") // ┐ is 3 bytes
	w.Write([]byte("ab"))
	w.Write(box[:1])
	if got := w.take(); string(got) != "ab" {
		t.Fatalf("first frame %q, want %q", got, "ab")
	}
	w.Write(box[1:])
	if got := w.take(); string(got) != "┐09:13" {
		t.Fatalf("second frame %q, want %q", got, "┐09:13")
	}
	if got := w.take(); len(got) != 0 {
		t.Fatalf("third frame %q, want nothing", got)
	}
}

func TestTakeReplacesBytesThatAreNoUTF8(t *testing.T) {
	w := new(wsBufferWriter)
	w.Write([]byte("a\xffb\x80"))
	if got := w.take(); !utf8.Valid(got) || string(got) != "a\uFFFDb\uFFFD" {
		t.Fatalf("frame %q, want valid UTF-8", got)
	}
}

// The ssh session writes while the ticker flushes: nothing may be lost or cut (go test -race).
func TestTakeWhileTheShellWrites(t *testing.T) {
	w := new(wsBufferWriter)
	want := bytes.Repeat([]byte("─│┌┐⣿é ab"), 5000)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for rest, i := want, 0; len(rest) > 0; i++ {
			n := min(len(rest), 1+i%37) // cut anywhere, inside characters too
			w.Write(rest[:n])
			rest = rest[n:]
		}
	}()
	var got bytes.Buffer
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for finished := false; !finished; {
		select {
		case <-done:
			finished = true
		default:
		}
		frame := w.take()
		if !utf8.Valid(frame) {
			t.Fatalf("frame is no UTF-8: %q", frame)
		}
		got.Write(frame)
	}
	got.Write(w.take())
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("frames lost or changed bytes: got %d bytes, want %d", got.Len(), len(want))
	}
}

// What the browser gets: a frame of the shell's output, cut inside a character, is no UTF-8 and fails its socket.
func TestFlushSendsWholeUTF8(t *testing.T) {
	frames := make(chan []byte, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(rw, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			_, p, err := c.ReadMessage()
			if err != nil {
				return
			}
			frames <- p
		}
	}))
	defer srv.Close()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	w := new(wsBufferWriter)
	box := []byte("ab┐")
	w.Write(box[:3])
	if err := flushComboOutput(w, ws); err != nil {
		t.Fatal(err)
	}
	w.Write(box[3:])
	if err := flushComboOutput(w, ws); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for i := 0; i < 2; i++ {
		frame := <-frames
		if !utf8.Valid(frame) {
			t.Fatalf("frame %d is no UTF-8: %q", i+1, frame)
		}
		got = append(got, frame...)
	}
	if string(got) != "ab┐" {
		t.Fatalf("got %q, want %q", got, "ab┐")
	}
}
