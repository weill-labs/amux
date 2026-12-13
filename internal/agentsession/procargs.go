package agentsession

import (
	"bytes"
	"encoding/binary"
)

// parseProcArgs2 decodes the macOS kern.procargs2 buffer: an int32 argc
// (little-endian on every Mac amux runs on), the executable path, NUL padding, then argc NUL-terminated
// arguments (the environment follows them).
func parseProcArgs2(raw []byte) ([]string, bool) {
	if len(raw) < 4 {
		return nil, false
	}
	argc := int(int32(binary.LittleEndian.Uint32(raw[:4])))
	if argc <= 0 {
		return nil, false
	}
	rest := raw[4:]
	// Skip the executable path and the NUL padding after it.
	end := bytes.IndexByte(rest, 0)
	if end < 0 {
		return nil, false
	}
	rest = bytes.TrimLeft(rest[end:], "\x00")
	args := make([]string, 0, argc)
	for len(args) < argc {
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			return nil, false
		}
		args = append(args, string(rest[:end]))
		rest = rest[end+1:]
	}
	return args, true
}
