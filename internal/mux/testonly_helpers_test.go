package mux

import (
	"bytes"
	"encoding/json"
)

// Helpers used only by tests; production code does not call them.

// FormatMetaSequence builds the escape sequence for a metadata update.
func FormatMetaSequence(update MetaUpdate) []byte {
	jsonData, _ := json.Marshal(update)
	var buf bytes.Buffer
	buf.Write(amuxMetaPrefix)
	buf.Write(jsonData)
	buf.WriteByte(0x07)
	return buf.Bytes()
}
