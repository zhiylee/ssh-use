package protocol

import (
	"bytes"
	"testing"
)

func TestChunkOwnsBinaryData(t *testing.T) {
	data := []byte{0, 255, 128, 10}
	msg := Chunk("stdout_chunk", "job", 9, data)
	data[0] = 42
	if !bytes.Equal(msg.Payload, []byte{0, 255, 128, 10}) || msg.Seq != 9 {
		t.Fatal(msg)
	}
}
