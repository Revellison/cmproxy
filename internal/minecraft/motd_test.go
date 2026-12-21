package minecraft

import (
	"bufio"
	"bytes"
	"testing"
)

func TestPacket(t *testing.T) {
	for _, size := range []int{0, 125, 126, 1024, 65534} {
		var buf bytes.Buffer
		payload := bytes.Repeat([]byte{7}, size)
		if err := writePacket(&buf, 256, payload); err != nil {
			t.Fatal(err)
		}
		id, b, err := readPacket(bufio.NewReader(&buf))
		if id != 256 || err != nil || !bytes.Equal(b, payload) {
			t.Fatalf("size %d: id=%d err=%v", size, id, err)
		}
	}
}
func TestInvalidPacket(t *testing.T) {
	for _, b := range [][]byte{{0}, {1, 128}, {2, 0}, {129, 128, 4}} {
		if _, _, err := readPacket(bufio.NewReader(bytes.NewReader(b))); err == nil {
			t.Errorf("accepted %x", b)
		}
	}
}
