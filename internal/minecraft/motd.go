package minecraft

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"
)

// Минимальная реализация Minecraft Java протокола (handshake/status/login),
// чтобы при выключенном туннеле игрок видел понятное сообщение, а не «connection refused».

const motdLine1 = "cmproxy выключен"
const motdLine2 = "Нажми на иконку cmproxy в трее"

func readPacket(r *bufio.Reader) (id int, data []byte, err error) {
	length, err := binary.ReadUvarint(r)
	if err != nil {
		return 0, nil, err
	}
	if length == 0 || length > 1<<16 {
		return 0, nil, errors.New("bad packet length")
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	v, n := binary.Uvarint(buf)
	if n <= 0 {
		return 0, nil, errors.New("bad packet id")
	}
	return int(v), buf[n:], nil
}

func writePacket(w io.Writer, id int, payload []byte) error {
	var header [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(header[:], uint64(id))
	out := make([]byte, 0, binary.MaxVarintLen64+n+len(payload))
	out = binary.AppendUvarint(out, uint64(n+len(payload)))
	out = append(out, header[:n]...)
	out = append(out, payload...)
	_, err := w.Write(out)
	return err
}

// readVI читает VarInt из буфера, возвращает значение (как int32) и число байт.
func readVI(b []byte) (int, int) {
	v, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0
	}
	return int(int32(uint32(v))), n
}

func mcString(s string) []byte {
	out := binary.AppendUvarint(nil, uint64(len(s)))
	return append(out, s...)
}

func ServeMOTD(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	r := bufio.NewReader(c)

	id, data, err := readPacket(r)
	if err != nil || id != 0 {
		return
	}
	proto, n := readVI(data)
	if n == 0 {
		return
	}
	data = data[n:]
	sl, n := readVI(data)
	if n == 0 || sl < 0 || sl > len(data)-n {
		return
	}
	data = data[n+sl:]
	if len(data) < 2 {
		return
	}
	data = data[2:] // порт
	state, n := readVI(data)
	if n == 0 {
		return
	}

	switch state {
	case 1: // status
		for i := 0; i < 2; i++ {
			id, payload, err := readPacket(r)
			if err != nil {
				return
			}
			switch id {
			case 0:
				if writePacket(c, 0, mcString(statusJSON(proto))) != nil {
					return
				}
			case 1: // ping — эхо
				_ = writePacket(c, 1, payload)
				return
			default:
				return
			}
		}
	case 2, 3: // login / transfer
		msg, _ := json.Marshal(map[string]any{
			"text":  motdLine1 + "\n",
			"color": "red",
			"extra": []any{map[string]any{"text": motdLine2, "color": "gray"}},
		})
		_ = writePacket(c, 0, mcString(string(msg)))
	}
}

func statusJSON(proto int) string {
	b, _ := json.Marshal(map[string]any{
		"version": map[string]any{"name": "cmproxy", "protocol": proto},
		"players": map[string]any{"max": 0, "online": 0},
		"description": map[string]any{
			"text":  motdLine1 + "\n",
			"color": "red",
			"extra": []any{map[string]any{"text": motdLine2, "color": "gray"}},
		},
	})
	return string(b)
}
